package chains

import (
	"encoding/json"
	"fmt"
	"io/ioutil"
	"net/http"
	"time"

	utils "github.com/xenowits/nakamoto-coefficient-calculator/core/utils"
)

type ApiResponse struct {
	LastUpdated  string    `json:"last_updated"`
	Validators   []int64   `json:"active_validator_balances"`
}

type ApiErrorResponse struct {
	Code         int       `json:"code"`
	Message      string    `json:"message"`
}

func Pulsechain() (int, error) {
	url := "https://api.korkey.tech/pulsechain/validator_data.json"
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		// resp is nil when err != nil; never touch it here.
		return 0, fmt.Errorf("pulsechain api unreachable: %w", err)
	}
	defer resp.Body.Close()

	body, err := ioutil.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}

	if resp.StatusCode != http.StatusOK {
		var errResp ApiErrorResponse
		if json.Unmarshal(body, &errResp) == nil && errResp.Message != "" {
			return 0, fmt.Errorf("pulsechain api returned status %d: %s", resp.StatusCode, errResp.Message)
		}
		return 0, fmt.Errorf("pulsechain api returned status %d", resp.StatusCode)
	}

	var response ApiResponse
	err = json.Unmarshal(body, &response)
	if err != nil {
		return 0, err
	}

	if len(response.Validators) == 0 {
		return 0, fmt.Errorf("pulsechain api returned no validators")
	}

	totalStaked := utils.CalculateTotalVotingPower(response.Validators)
	fmt.Println("Total voting power:", totalStaked)

	// Now we're ready to calculate the nakamoto coefficient
	nakamotoCoefficient := utils.CalcNakamotoCoefficient(totalStaked, response.Validators)
	fmt.Println("The Nakamoto coefficient for Pulsechain is", nakamotoCoefficient)

	return nakamotoCoefficient, nil
}
