package chains

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	utils "github.com/xenowits/nakamoto-coefficient-calculator/core/utils"
)

// Sui's public fullnodes dropped JSON-RPC (suix_getLatestSuiSystemState) in
// July 2026, so the active validator set is read from Sui GraphQL instead.
var suiGraphQLURL = "https://graphql.mainnet.sui.io/graphql"

// suiValidatorsQuery pages through the current epoch's active validators.
// 50 is the largest page size the endpoint accepts.
const suiValidatorsQuery = `query($after: String) {
  epoch {
    validatorSet {
      activeValidators(first: 50, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes { contents { json } }
      }
    }
  }
}`

// suiMaxPages bounds pagination in case the endpoint keeps reporting more pages.
const suiMaxPages = 20

type suiGraphQLResponse struct {
	Data *struct {
		Epoch *struct {
			ValidatorSet struct {
				ActiveValidators struct {
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
					Nodes []struct {
						Contents struct {
							JSON struct {
								VotingPower string `json:"voting_power"`
							} `json:"json"`
						} `json:"contents"`
					} `json:"nodes"`
				} `json:"activeValidators"`
			} `json:"validatorSet"`
		} `json:"epoch"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

func Sui() (int, error) {
	votingPowers, err := fetchSuiVotingPowers()
	if err != nil {
		return 0, fmt.Errorf("failed to fetch data for sui: %w", err)
	}

	sort.Slice(votingPowers, func(i, j int) bool {
		return votingPowers[i].Cmp(&votingPowers[j]) > 0
	})

	// Sui normalizes voting power so the active set totals 10,000.
	totalVotingPower := utils.CalculateTotalVotingPowerBigNums(votingPowers)
	if totalVotingPower.Sign() == 0 {
		return 0, errors.New("sui active validators have zero total voting power")
	}

	nakamotoCoefficient := utils.CalcNakamotoCoefficientBigNums(totalVotingPower, votingPowers)
	log.Printf("The Nakamoto coefficient for sui is %d (%d validators, total voting power %s)",
		nakamotoCoefficient, len(votingPowers), totalVotingPower)

	return nakamotoCoefficient, nil
}

// fetchSuiVotingPowers returns the voting power of every active validator.
// Any error, empty page or unparsable value fails the whole fetch rather than
// yielding a partial set, which would skew the coefficient.
func fetchSuiVotingPowers() ([]big.Int, error) {
	var (
		votingPowers []big.Int
		after        *string
	)

	for page := 0; page < suiMaxPages; page++ {
		resp, err := querySuiGraphQL(map[string]any{"after": after})
		if err != nil {
			return nil, err
		}

		validators := resp.Data.Epoch.ValidatorSet.ActiveValidators
		for _, node := range validators.Nodes {
			vp, err := strconv.ParseInt(node.Contents.JSON.VotingPower, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("parse sui voting power %q: %w", node.Contents.JSON.VotingPower, err)
			}
			votingPowers = append(votingPowers, *big.NewInt(vp))
		}

		if !validators.PageInfo.HasNextPage {
			if len(votingPowers) == 0 {
				return nil, errors.New("no active sui validators returned")
			}
			return votingPowers, nil
		}
		if validators.PageInfo.EndCursor == "" {
			return nil, errors.New("sui graphql reported another page without a cursor")
		}
		cursor := validators.PageInfo.EndCursor
		after = &cursor
	}

	return nil, fmt.Errorf("sui validator set exceeded %d pages", suiMaxPages)
}

func querySuiGraphQL(variables map[string]any) (suiGraphQLResponse, error) {
	ctx, cancelFunc := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelFunc()

	requestBody, err := json.Marshal(map[string]any{"query": suiValidatorsQuery, "variables": variables})
	if err != nil {
		return suiGraphQLResponse{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, suiGraphQLURL, bytes.NewReader(requestBody))
	if err != nil {
		return suiGraphQLResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return suiGraphQLResponse{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return suiGraphQLResponse{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return suiGraphQLResponse{}, fmt.Errorf("sui graphql returned status %d: %.200s", resp.StatusCode, body)
	}

	var response suiGraphQLResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return suiGraphQLResponse{}, fmt.Errorf("decode sui graphql response: %w", err)
	}
	if len(response.Errors) > 0 {
		msgs := make([]string, len(response.Errors))
		for i, e := range response.Errors {
			msgs[i] = e.Message
		}
		return suiGraphQLResponse{}, fmt.Errorf("sui graphql error: %s", strings.Join(msgs, "; "))
	}
	if response.Data == nil || response.Data.Epoch == nil {
		return suiGraphQLResponse{}, errors.New("sui graphql response has no epoch data")
	}

	return response, nil
}
