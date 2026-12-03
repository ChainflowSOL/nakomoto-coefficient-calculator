package chains

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

// ethereumCoefficientURL serves the operator Nakamoto coefficient from nakamoto.kyne.eu, rebuilt daily
// from pintail's attributed validator set (https://pintail.xyz/staking/, CC BY 4.0). No API key needed.
// A variable so tests can point it at a local server.
var ethereumCoefficientURL = "https://nakamoto.kyne.eu/data/coefficient.json"

// ethereumMaxAge rejects a summary that has stopped updating, so the last good value is kept instead.
const ethereumMaxAge = 10 * 24 * time.Hour

type ethereumThresholds struct {
	N33 int `json:"n33"`
	N50 int `json:"n50"`
	N67 int `json:"n67"`
}

type ethereumCoefficient struct {
	Date      string                        `json:"date"`
	Operators map[string]ethereumThresholds `json:"operators"`
}

// Ethereum counts node operators (whoever runs the validator keys, with common owners merged, e.g.
// Staked into Kraken), not validators or staking pools: Lido's stake is split across the operators that
// run it. It takes the pessimistic scenario, which shares large unattributed groups of validators
// among the operators already known to run stake for others, in line with Nakaflow's aim of a
// conservative estimate. The threshold is one third, as for every other chain here.
func Ethereum() (int, error) {
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Get(ethereumCoefficientURL)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("nakamoto.kyne.eu returned status %d", resp.StatusCode)
	}

	var c ethereumCoefficient
	if err := json.Unmarshal(body, &c); err != nil {
		return 0, fmt.Errorf("failed to parse ethereum coefficient: %v", err)
	}
	date, err := time.Parse("2006-01-02", c.Date)
	if err != nil {
		return 0, fmt.Errorf("ethereum coefficient has no valid date: %q", c.Date)
	}
	if age := time.Since(date); age > ethereumMaxAge {
		return 0, fmt.Errorf("ethereum coefficient is stale: data through %s", c.Date)
	}
	p, ok := c.Operators["pessimistic"]
	if !ok || p.N33 <= 0 {
		return 0, fmt.Errorf("ethereum coefficient has no pessimistic operator count")
	}

	log.Printf("The Nakamoto coefficient for Ethereum is %d (operators, pessimistic, data through %s)", p.N33, c.Date)
	return p.N33, nil
}
