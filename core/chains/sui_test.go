package chains

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// suiTestPage renders one GraphQL page of validators with the given voting powers.
func suiTestPage(next string, powers ...int) string {
	nodes := make([]string, len(powers))
	for i, p := range powers {
		nodes[i] = fmt.Sprintf(`{"contents":{"json":{"voting_power":"%d"}}}`, p)
	}
	return fmt.Sprintf(`{"data":{"epoch":{"validatorSet":{"activeValidators":{"pageInfo":{"hasNextPage":%t,"endCursor":%q},"nodes":[%s]}}}}}`,
		next != "", next, strings.Join(nodes, ","))
}

func withSuiServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	orig := suiGraphQLURL
	suiGraphQLURL = srv.URL
	t.Cleanup(func() { suiGraphQLURL = orig })
}

func TestSuiFollowsPagination(t *testing.T) {
	withSuiServer(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Variables struct {
				After *string `json:"after"`
			} `json:"variables"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if req.Variables.After == nil {
			fmt.Fprint(w, suiTestPage("c1", 2500, 2000))
			return
		}
		fmt.Fprint(w, suiTestPage("", 3000, 2500))
	})

	// Across both pages: 3000 (30%) + 2500 passes 33% of 10,000.
	// Stopping after page 1 would give 1 (2500 of 4500).
	nc, err := Sui()
	if err != nil || nc != 2 {
		t.Fatalf("got nc=%d err=%v, want nc=2", nc, err)
	}
}

// A rejected request must surface as an error, never as a coefficient of 0.
func TestSuiErrorsAreNotZero(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"graphql error": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"data":null,"errors":[{"message":"Page size is too large"}]}`)
		},
		"json-rpc style error": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"jsonrpc":"2.0","error":{"code":-32601,"message":"Method not found"},"id":null}`)
		},
		"rate limited": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
		},
		"empty validator set": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, suiTestPage(""))
		},
		"bad voting power": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"data":{"epoch":{"validatorSet":{"activeValidators":{"pageInfo":{"hasNextPage":false},"nodes":[{"contents":{"json":{"voting_power":"n/a"}}}]}}}}}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			withSuiServer(t, handler)
			if nc, err := Sui(); err == nil {
				t.Fatalf("got nc=%d with no error", nc)
			}
		})
	}
}
