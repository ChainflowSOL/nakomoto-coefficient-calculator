package chains

// Solana's Nakamoto coefficient is computed per operator, not per validator:
// a team running 25 vote accounts is one point of failure, not 25.
//
// Stake comes straight from the chain (getVoteAccounts). Validators are then
// grouped into operators using, in order of precedence:
//
//  1. Manual overrides from the entities file.
//  2. Marinade's operator labels (validators-api.marinade.finance).
//  3. gossip.solstack.app clusters, built from gossip handoffs, shared
//     withdraw authorities and co-tenancy. Only validators left unplaced by
//     1-2 are grouped this way, so a cluster link can't chain two separately
//     labelled operators together.
//  4. The validator's normalized on-chain name.
//  5. Otherwise the identity itself, treated as an independent operator.
//
// Marinade and solstack data are cached on disk, so an outage or a restart
// reuses the last good grouping instead of silently falling back to counting
// validators.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	utils "github.com/xenowits/nakamoto-coefficient-calculator/core/utils"
)

// --- CONFIGURATION ---

// Try multiple paths for the entities file (Docker path, then local paths)
var EntitiesFilePaths = []string{
	"/app/solana_entities.json",
	"/app/keybase_ids.json",
	"solana_entities.json",
	"keybase_ids.json",
	"core/chains/solana_entities.json",
	"core/chains/keybase_ids.json",
	"core/utils/keybase_ids.json",
}

// solanaRPCURLs are tried in order; SOLANA_RPC_URL, if set, is tried first.
var solanaRPCURLs = []string{
	"https://api.mainnet-beta.solana.com",
	"https://solana-rpc.publicnode.com",
}

const (
	marinadeValidatorsURL = "https://validators-api.marinade.finance/validators"
	solstackClustersURL   = "https://gossip.solstack.app/v1/clusters?limit=500"
	solanaUserAgent       = "nakaflow (+https://nakaflow.io)"

	// marinadePrivateOperator is Marinade's catch-all for unnamed private
	// validators. It spans several unrelated operators, so it is ignored.
	marinadePrivateOperator = "Private operator"

	defaultSolanaMetadataCache = "/app/data/solana_metadata.json"
)

// How a validator was assigned to its operator; exposed per validator in
// /solana-details so every grouping can be checked.
const (
	groupedByOverride = "override"
	groupedByMarinade = "marinade"
	groupedBySolstack = "solstack"
	groupedByName     = "name"
	groupedByIdentity = "identity"
)

// --- DATA STRUCTURES ---

type EntityOverrideMap map[string][]string

type EntityDetail struct {
	Rank       int     `json:"rank"`
	Name       string  `json:"name"`
	StakeSOL   float64 `json:"stake_sol"`
	Percent    float64 `json:"percent"`
	Cumulative float64 `json:"cumulative"`
	Commission float64 `json:"commission"`
	// SkipRate is the stake-weighted skip rate of the last completed epoch, as a fraction.
	SkipRate   float64 `json:"skip_rate"`
	IsVerified bool    `json:"is_verified"`
	// IsHardcoded is kept for API compatibility; stake is always on-chain now.
	IsHardcoded bool            `json:"is_hardcoded"`
	Validators  []ValidatorInfo `json:"validators"`
}

type ValidatorInfo struct {
	Pubkey    string  `json:"pubkey"`
	Moniker   string  `json:"moniker"`
	StakeSOL  float64 `json:"stake_sol"`
	GroupedBy string  `json:"grouped_by"`
}

var SolanaNakamotoDetails []EntityDetail

type solanaVoteAccount struct {
	NodePubkey     string `json:"nodePubkey"`
	ActivatedStake uint64 `json:"activatedStake"`
	Commission     int    `json:"commission"`
}

type solanaVoteAccountsResponse struct {
	Result *struct {
		Current []solanaVoteAccount `json:"current"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type marinadeEpochStat struct {
	SkipRate   *float64 `json:"skip_rate"`
	EpochEndAt *string  `json:"epoch_end_at"`
}

type marinadeValidator struct {
	Identity   string              `json:"identity"`
	InfoName   *string             `json:"info_name"`
	Operator   *string             `json:"operator"`
	Verified   bool                `json:"verified"`
	EpochStats []marinadeEpochStat `json:"epoch_stats"`
}

type marinadeValidatorsResponse struct {
	Validators []marinadeValidator `json:"validators"`
	TotalCount int                 `json:"total_count"`
}

type solstackClustersResponse struct {
	Clusters []struct {
		Anchor     string  `json:"anchor"`
		Name       *string `json:"name"`
		Validators []struct {
			Identity string `json:"identity"`
		} `json:"validators"`
	} `json:"clusters"`
}

// solanaValidatorMeta is what we keep per identity from Marinade.
type solanaValidatorMeta struct {
	Name     string  `json:"name"`
	Operator string  `json:"operator"`
	Verified bool    `json:"verified"`
	SkipRate float64 `json:"skip_rate"`
}

type solanaCluster struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

// solanaMetadata is the grouping data that doesn't come from the chain. It is
// persisted so a restart or an upstream outage reuses the last good copy.
type solanaMetadata struct {
	Validators   map[string]solanaValidatorMeta `json:"validators"`
	ValidatorsAt time.Time                      `json:"validators_at"`
	Clusters     []solanaCluster                `json:"clusters"`
	ClustersAt   time.Time                      `json:"clusters_at"`
}

var solanaMeta *solanaMetadata

type solanaPlacement struct {
	Entity    string
	GroupedBy string
	Verified  bool
}

// --- HELPER FUNCTIONS ---

func loadEntityOverrides() map[string]string {
	var file *os.File
	var err error
	var loadedPath string

	for _, path := range EntitiesFilePaths {
		file, err = os.Open(path)
		if err == nil {
			loadedPath = path
			break
		}
	}

	if file == nil {
		log.Printf("⚠️ No manual entities file found at any of %v. Using auto-grouping only.", EntitiesFilePaths)
		return make(map[string]string)
	}
	defer file.Close()

	byteValue, _ := io.ReadAll(file)
	var manualMap EntityOverrideMap
	if err := json.Unmarshal(byteValue, &manualMap); err != nil {
		log.Printf("❌ Error parsing entities file %s: %v", loadedPath, err)
		return make(map[string]string)
	}

	pubkeyToEntity := make(map[string]string)
	for entityName, pubkeys := range manualMap {
		for _, pubkey := range pubkeys {
			pubkeyToEntity[pubkey] = entityName
		}
	}

	log.Printf("✅ Loaded %d manual validator overrides from %s.", len(pubkeyToEntity), loadedPath)
	return pubkeyToEntity
}

// fetchSolanaJSON performs a request and decodes a 200 response into out.
// Any other status is an error, so a rate-limit page is never read as data.
func fetchSolanaJSON(method, url string, body io.Reader, timeout time.Duration, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", solanaUserAgent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return fmt.Errorf("%s returned status %d: %s", url, resp.StatusCode, snippet)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func fetchVoteAccounts() ([]solanaVoteAccount, error) {
	urls := solanaRPCURLs
	if u := os.Getenv("SOLANA_RPC_URL"); u != "" {
		urls = append([]string{u}, solanaRPCURLs...)
	}

	var lastErr error
	for _, url := range urls {
		var resp solanaVoteAccountsResponse
		payload := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"getVoteAccounts"}`)
		err := fetchSolanaJSON(http.MethodPost, url, payload, time.Minute, &resp)
		switch {
		case err != nil:
			lastErr = err
		case resp.Error != nil:
			lastErr = fmt.Errorf("%s: rpc error %d: %s", url, resp.Error.Code, resp.Error.Message)
		case resp.Result == nil || len(resp.Result.Current) == 0:
			lastErr = fmt.Errorf("%s: no vote accounts returned", url)
		default:
			return resp.Result.Current, nil
		}
		log.Printf("⚠️ Solana: getVoteAccounts failed: %v", lastErr)
	}
	return nil, lastErr
}

func (v marinadeValidator) meta() solanaValidatorMeta {
	m := solanaValidatorMeta{Verified: v.Verified}
	if v.InfoName != nil {
		m.Name = *v.InfoName
	}
	if v.Operator != nil && *v.Operator != marinadePrivateOperator {
		m.Operator = *v.Operator
	}
	// epoch_stats is newest first and usually starts with the running epoch.
	for _, e := range v.EpochStats {
		if e.EpochEndAt != nil && e.SkipRate != nil {
			m.SkipRate = *e.SkipRate
			break
		}
	}
	return m
}

func fetchMarinadeValidators() (map[string]solanaValidatorMeta, error) {
	const pageSize = 500
	out := make(map[string]solanaValidatorMeta)
	for offset := 0; ; offset += pageSize {
		var page marinadeValidatorsResponse
		url := fmt.Sprintf("%s?limit=%d&offset=%d", marinadeValidatorsURL, pageSize, offset)
		if err := fetchSolanaJSON(http.MethodGet, url, nil, 2*time.Minute, &page); err != nil {
			return nil, err
		}
		for _, v := range page.Validators {
			out[v.Identity] = v.meta()
		}
		if len(page.Validators) < pageSize || offset+pageSize >= page.TotalCount {
			break
		}
	}
	if len(out) == 0 {
		return nil, errors.New("marinade returned no validators")
	}
	return out, nil
}

func fetchSolstackClusters() ([]solanaCluster, error) {
	var resp solstackClustersResponse
	if err := fetchSolanaJSON(http.MethodGet, solstackClustersURL, nil, time.Minute, &resp); err != nil {
		return nil, err
	}
	if len(resp.Clusters) == 0 {
		return nil, errors.New("solstack returned no clusters")
	}

	out := make([]solanaCluster, 0, len(resp.Clusters))
	for _, c := range resp.Clusters {
		// Unnamed clusters are shown under their anchor, like unnamed validators.
		name := c.Anchor
		if c.Name != nil && *c.Name != "" {
			name = *c.Name
		}
		members := make([]string, 0, len(c.Validators))
		for _, v := range c.Validators {
			members = append(members, v.Identity)
		}
		out = append(out, solanaCluster{Name: name, Members: members})
	}
	return out, nil
}

func solanaMetadataCachePath() string {
	if p := os.Getenv("SOLANA_METADATA_CACHE"); p != "" {
		return p
	}
	return defaultSolanaMetadataCache
}

func describeFetch(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Format(time.RFC3339)
}

func readSolanaMetadataCache() *solanaMetadata {
	meta := &solanaMetadata{}
	b, err := os.ReadFile(solanaMetadataCachePath())
	if err != nil {
		return meta
	}
	if err := json.Unmarshal(b, meta); err != nil {
		log.Printf("⚠️ Solana: ignoring unreadable metadata cache: %v", err)
		return &solanaMetadata{}
	}
	log.Printf("Solana: loaded cached operator data (Marinade %s, solstack %s)",
		describeFetch(meta.ValidatorsAt), describeFetch(meta.ClustersAt))
	return meta
}

func writeSolanaMetadataCache(meta *solanaMetadata) {
	b, err := json.Marshal(meta)
	if err != nil {
		log.Printf("⚠️ Solana: can't encode metadata cache: %v", err)
		return
	}
	path := solanaMetadataCachePath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		log.Printf("⚠️ Solana: can't write metadata cache to %s, keeping it in memory only: %v", path, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("⚠️ Solana: can't replace metadata cache %s: %v", path, err)
	}
}

// refreshSolanaMetadata fetches Marinade and solstack data, keeping the last
// good copy of whichever source fails.
func refreshSolanaMetadata() *solanaMetadata {
	if solanaMeta == nil {
		solanaMeta = readSolanaMetadataCache()
	}

	now := time.Now().UTC()
	updated := false

	if v, err := fetchMarinadeValidators(); err != nil {
		log.Printf("⚠️ Solana: Marinade fetch failed, using data from %s: %v", describeFetch(solanaMeta.ValidatorsAt), err)
	} else {
		solanaMeta.Validators, solanaMeta.ValidatorsAt = v, now
		updated = true
	}

	if c, err := fetchSolstackClusters(); err != nil {
		log.Printf("⚠️ Solana: solstack fetch failed, using data from %s: %v", describeFetch(solanaMeta.ClustersAt), err)
	} else {
		solanaMeta.Clusters, solanaMeta.ClustersAt = c, now
		updated = true
	}

	if updated {
		writeSolanaMetadataCache(solanaMeta)
	}
	return solanaMeta
}

// placeSolanaValidators assigns each identity to an operator following the
// precedence described at the top of this file.
func placeSolanaValidators(identities []string, overrides map[string]string, meta map[string]solanaValidatorMeta, clusters []solanaCluster) map[string]solanaPlacement {
	staked := make(map[string]bool, len(identities))
	placed := make(map[string]solanaPlacement, len(identities))

	for _, id := range identities {
		staked[id] = true
		if name, ok := overrides[id]; ok {
			placed[id] = solanaPlacement{Entity: name, GroupedBy: groupedByOverride, Verified: true}
		} else if m := meta[id]; m.Operator != "" {
			placed[id] = solanaPlacement{Entity: m.Operator, GroupedBy: groupedByMarinade, Verified: m.Verified}
		}
	}

	for _, c := range clusters {
		for _, id := range c.Members {
			if _, done := placed[id]; staked[id] && !done {
				placed[id] = solanaPlacement{Entity: c.Name, GroupedBy: groupedBySolstack}
			}
		}
	}

	for _, id := range identities {
		if _, done := placed[id]; done {
			continue
		}
		if name := normalizeEntityName(meta[id].Name); name != "" {
			placed[id] = solanaPlacement{Entity: name, GroupedBy: groupedByName}
		} else if entity := normalizeVanityPubkey(id); entity != id {
			placed[id] = solanaPlacement{Entity: entity, GroupedBy: groupedByName}
		} else {
			placed[id] = solanaPlacement{Entity: id, GroupedBy: groupedByIdentity}
		}
	}

	return placed
}

// operatorsToExceed returns how many of the largest operators together hold
// more than frac of total stake. stakes must be sorted in descending order.
func operatorsToExceed(stakes []uint64, total uint64, frac float64) int {
	var cumulative uint64
	for i, s := range stakes {
		cumulative += s
		if float64(cumulative) > frac*float64(total) {
			return i + 1
		}
	}
	return len(stakes)
}

var (
	entitySuffixRe   = regexp.MustCompile(`[|(:].*`)
	entityTrailNumRe = regexp.MustCompile(`\s*\d+$`)
)

// normalizeEntityName maps validator names to canonical entity names.
// This handles cases where entities run multiple validators with slightly different names.
func normalizeEntityName(name string) string {
	lower := strings.ToLower(name)

	// --- Major exchanges & custodians ---
	if strings.Contains(lower, "coinbase") {
		return "Coinbase"
	}
	if strings.Contains(lower, "binance") {
		return "Binance"
	}
	if strings.Contains(lower, "kraken") {
		return "Kraken"
	}
	if strings.Contains(lower, "upbit") {
		return "Upbit Staking"
	}
	if strings.Contains(lower, "okx") || strings.Contains(lower, "okex") {
		return "OKX"
	}
	if strings.Contains(lower, "bybit") {
		return "Bybit"
	}
	if strings.Contains(lower, "bitfinex") {
		return "Bitfinex"
	}
	if strings.Contains(lower, "crypto.com") || strings.Contains(lower, "cryptocom") {
		return "Crypto.com"
	}
	if strings.Contains(lower, "hashkey") {
		return "HashKey"
	}

	// --- Major staking providers ---
	if strings.Contains(lower, "ledger by figment") {
		return "Figment"
	}
	if strings.Contains(lower, "figment") {
		return "Figment"
	}
	if strings.Contains(lower, "everstake") {
		return "Everstake"
	}
	// Chorus One was acquired by Bitwise; Bitwise validators are run separately from Helius.
	if strings.Contains(lower, "chorus") && strings.Contains(lower, "one") {
		return "Bitwise"
	}
	if strings.Contains(lower, "chorusone") {
		return "Bitwise"
	}
	if strings.Contains(lower, "p2p") && (strings.Contains(lower, "validator") || strings.Contains(lower, "staking") || strings.Contains(lower, ".org")) {
		return "P2P Validator"
	}
	if lower == "p2p" || strings.HasPrefix(lower, "p2p.") {
		return "P2P Validator"
	}
	if strings.Contains(lower, "staking facilities") || strings.Contains(lower, "stakingfacilities") {
		return "Staking Facilities"
	}
	if strings.Contains(lower, "twinstake") {
		return "Twinstake"
	}
	if strings.Contains(lower, "blockdaemon") {
		return "Blockdaemon"
	}
	if strings.Contains(lower, "allnodes") {
		return "Allnodes"
	}
	if strings.Contains(lower, "certus") && strings.Contains(lower, "one") {
		return "Certus One"
	}
	if strings.Contains(lower, "solflare") {
		return "SolFlare"
	}

	// --- Solana ecosystem entities ---
	if strings.Contains(lower, "helius") {
		return "Helius"
	}
	if strings.Contains(lower, "jupiter") || strings.Contains(lower, "jup.ag") {
		return "Jupiter"
	}
	if strings.HasPrefix(lower, "mrgn") || strings.Contains(lower, "marginfi") {
		return "mrgn"
	}
	if strings.Contains(lower, "marinade") {
		return "Marinade"
	}
	if strings.Contains(lower, "blazestake") || strings.Contains(lower, "blaze") {
		return "BlazeStake"
	}
	if strings.Contains(lower, "lido") {
		return "Lido"
	}

	// --- Institutional ---
	if strings.Contains(lower, "galaxy") {
		return "Galaxy"
	}
	if strings.Contains(lower, "bitwise") {
		return "Bitwise"
	}
	if strings.Contains(lower, "sol strategies") || strings.Contains(lower, "solstrategies") {
		return "Sol Strategies"
	}
	if strings.Contains(lower, "forward") && strings.Contains(lower, "industr") {
		return "Forward Industries"
	}

	// --- Infrastructure providers ---
	// No "triton" rule: validators advertise "Triton.One" RPC in their names.
	// Triton's own validators come from Marinade's operator label.
	if strings.Contains(lower, "kiln") {
		return "Kiln"
	}
	if strings.Contains(lower, "syndica") {
		return "Syndica"
	}

	// --- Generic cleanup: strip pipe/colon/paren suffixes, then trailing numbers ---
	// Names that merely advertise a client or MEV setup (e.g. "... | Jito BAM")
	// keep their own prefix, so unrelated operators aren't merged.
	clean := strings.TrimSpace(entitySuffixRe.ReplaceAllString(name, ""))
	clean = entityTrailNumRe.ReplaceAllString(clean, "")
	return strings.TrimSpace(clean)
}

// --- MAIN FUNCTION ---

func Solana() (int, error) {
	// 1. ON-CHAIN STAKE (delinquent validators excluded)
	votes, err := fetchVoteAccounts()
	if err != nil {
		return 0, fmt.Errorf("fetch solana vote accounts: %w", err)
	}

	stakeByID := make(map[string]uint64)
	commByID := make(map[string]float64) // stake-weighted commission sum
	var totalStake uint64
	for _, v := range votes {
		if v.ActivatedStake == 0 {
			continue
		}
		stakeByID[v.NodePubkey] += v.ActivatedStake
		commByID[v.NodePubkey] += float64(v.ActivatedStake) * float64(v.Commission)
		totalStake += v.ActivatedStake
	}
	if totalStake == 0 {
		return 0, errors.New("no active stake returned for solana")
	}

	// 2. OPERATOR DATA
	meta := refreshSolanaMetadata()
	if len(meta.Validators) == 0 {
		// Without operator labels the coefficient would quietly fall back to
		// counting validators and publish a misleading jump.
		return 0, errors.New("no Marinade operator data available (fetch failed and no cache)")
	}
	if len(meta.Clusters) == 0 {
		log.Println("⚠️ Solana: no solstack cluster data; operators found only through gossip analysis stay split")
	}

	identities := make([]string, 0, len(stakeByID))
	for id := range stakeByID {
		identities = append(identities, id)
	}
	placed := placeSolanaValidators(identities, loadEntityOverrides(), meta.Validators, meta.Clusters)

	// 3. GROUP VALIDATORS BY OPERATOR
	type entityAgg struct {
		stake        uint64
		weightedComm float64
		weightedSkip float64
		verified     bool
		validators   []ValidatorInfo
	}
	groups := make(map[string]*entityAgg)
	for _, id := range identities {
		p := placed[id]
		g, ok := groups[p.Entity]
		if !ok {
			g = &entityAgg{}
			groups[p.Entity] = g
		}
		stake := stakeByID[id]
		g.stake += stake
		g.weightedComm += commByID[id]
		g.weightedSkip += float64(stake) * meta.Validators[id].SkipRate
		g.verified = g.verified || p.Verified
		g.validators = append(g.validators, ValidatorInfo{
			Pubkey:    id,
			Moniker:   meta.Validators[id].Name,
			StakeSOL:  float64(stake) / 1e9,
			GroupedBy: p.GroupedBy,
		})
	}

	// 4. PREPARE FINAL LIST
	detailsList := make([]EntityDetail, 0, len(groups))
	for name, g := range groups {
		sort.Slice(g.validators, func(i, j int) bool {
			return g.validators[i].StakeSOL > g.validators[j].StakeSOL
		})
		detailsList = append(detailsList, EntityDetail{
			Name:       name,
			StakeSOL:   float64(g.stake) / 1e9,
			Commission: g.weightedComm / float64(g.stake),
			SkipRate:   g.weightedSkip / float64(g.stake),
			IsVerified: g.verified,
			Validators: g.validators,
		})
	}
	sort.Slice(detailsList, func(i, j int) bool { return detailsList[i].StakeSOL > detailsList[j].StakeSOL })

	var cumulative float64
	stakes := make([]uint64, len(detailsList))
	votingPowers := make([]big.Int, len(detailsList))
	for i := range detailsList {
		d := &detailsList[i]
		d.Rank = i + 1
		d.Percent = d.StakeSOL * 1e9 / float64(totalStake) * 100
		cumulative += d.Percent
		d.Cumulative = cumulative
		stakes[i] = groups[d.Name].stake
		votingPowers[i].SetUint64(stakes[i])
	}

	nakamotoCoefficient := utils.CalcNakamotoCoefficientBigNums(new(big.Int).SetUint64(totalStake), votingPowers)

	// Alpenglow's thresholds, logged for comparison while it rolls out.
	log.Printf("Calculated Solana NC: %d operators (Alpenglow: %d at 20%% safety, %d at 40%% liveness) across %d validators, %.2fM SOL",
		nakamotoCoefficient,
		operatorsToExceed(stakes, totalStake, 0.20),
		operatorsToExceed(stakes, totalStake, 0.40),
		len(identities), float64(totalStake)/1e15)

	if len(detailsList) > 300 {
		detailsList = detailsList[:300]
	}
	SolanaNakamotoDetails = detailsList

	return nakamotoCoefficient, nil
}

// normalizeVanityPubkey checks if a pubkey has a known vanity prefix
// (e.g., mrgn validators use pubkeys starting with "mrgn")
func normalizeVanityPubkey(pubkey string) string {
	lower := strings.ToLower(pubkey)

	if strings.HasPrefix(lower, "mrgn") {
		return "mrgn"
	}
	if strings.HasPrefix(lower, "jito") || strings.HasPrefix(lower, "j1to") {
		return "Jito"
	}

	// No vanity match, return the raw pubkey
	return pubkey
}
