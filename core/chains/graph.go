package chains

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"math/big"
	"net/http"
	"sort"

	utils "github.com/xenowits/nakamoto-coefficient-calculator/core/utils"
)

type GraphResponse struct {
	Data struct {
		Indexers []struct {
			Id           string `json:"id"`
			StakedTokens string `json:"stakedTokens"`
		} `json:"indexers"`
	} `json:"data"`
}

type GraphErrorResponse struct {
	Id      int    `json:"id"`
	Jsonrpc string `json:"jsonrpc"`
	Error   string `json:"error"`
}

func Graph() (int, error) {
	votingPowers := make([]big.Int, 0, 1000)

	// Sometimes, the gateway URL doesn't work idk why
	url := fmt.Sprintf("https://gateway.thegraph.com/network")
	// url := fmt.Sprintf("https://api.thegraph.com/subgraphs/name/graphprotocol/graph-network-mainnet")
	jsonReqData := []byte(`{"query":"{ indexers (first: 1000) { id stakedTokens } }","variables":{}}`)

	// Create a new request using http
	req, err := http.NewRequest("POST", url, bytes.NewBuffer(jsonReqData))
	if err != nil {
		return 0, err
	}
	req.Header.Add("Content-Type", "application/json")

	// Send req using http Client
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("graph gateway request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := ioutil.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("graph gateway returned status %d: %s", resp.StatusCode, string(body[:min(len(body), 200)]))
	}

	var response GraphResponse
	err = json.Unmarshal(body, &response)
	if err != nil {
		return 0, fmt.Errorf("graph: parse response: %w (body starts with: %s)", err, string(body[:min(len(body), 120)]))
	}

	// loop through the validators voting powers
	for _, ele := range response.Data.Indexers {
		n, ok := new(big.Int).SetString(ele.StakedTokens, 10)
		if !ok {
			return 0, fmt.Errorf("graph: couldn't parse staked tokens %q", ele.StakedTokens)
		} else {
			votingPowers = append(votingPowers, *n)
		}
	}

	// need to sort the powers in descending order since they are in random order
	sort.Slice(votingPowers, func(i, j int) bool {
		res := (&votingPowers[i]).Cmp(&votingPowers[j])
		if res == 1 {
			return true
		}
		return false
	})

	totalVotingPower := utils.CalculateTotalVotingPowerBigNums(votingPowers)
	fmt.Println("Total voting power:", totalVotingPower)

	// now we're ready to calculate the nakomoto coefficient
	nakamotoCoefficient := utils.CalcNakamotoCoefficientBigNums(totalVotingPower, votingPowers)
	fmt.Println("The Nakamoto coefficient for graph protocol is", nakamotoCoefficient)

	return nakamotoCoefficient, nil
}
