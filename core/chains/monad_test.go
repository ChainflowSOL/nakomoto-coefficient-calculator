package chains

import (
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func abiWord(v int64) string { return fmt.Sprintf("%064x", v) }

// fakeMonadRPC serves the staking precompile: one page holding every
// validator ID, and each validator's stake (word 6 of ValidatorInfo).
// failFor reports whether a given stake call should fail (HTTP 429).
func fakeMonadRPC(t *testing.T, stakes map[int64]int64, failFor func(id int64, attempt int) bool) {
	t.Helper()
	var mu sync.Mutex
	attempts := map[int64]int{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req RpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("bad request: %v", err)
			return
		}
		data := req.Params[0].(map[string]interface{})["data"].(string)
		data = strings.TrimPrefix(data, "0x")

		var result string
		switch {
		case strings.HasPrefix(data, SelectorGetValSet):
			result = abiWord(1) + abiWord(0) + abiWord(0x80) + abiWord(int64(len(stakes)))
			for id := int64(1); id <= int64(len(stakes)); id++ {
				result += abiWord(id)
			}
		case strings.HasPrefix(data, SelectorGetValInfo):
			id, _ := new(big.Int).SetString(data[len(SelectorGetValInfo):], 16)
			mu.Lock()
			attempts[id.Int64()]++
			attempt := attempts[id.Int64()]
			mu.Unlock()
			if failFor != nil && failFor(id.Int64(), attempt) {
				http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
				return
			}
			result = strings.Repeat(abiWord(0), 6) + abiWord(stakes[id.Int64()])
		default:
			t.Errorf("unexpected call data %q", data)
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":"0x%s"}`, result)
	}))
	t.Cleanup(srv.Close)

	origURL, origInterval, origDelays := MonadRPC, monadCallInterval, monadRetryDelays
	MonadRPC, monadCallInterval, monadRetryDelays = srv.URL, 0, []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { MonadRPC, monadCallInterval, monadRetryDelays = origURL, origInterval, origDelays })
}

// Ten equal validators: 4 are needed to exceed 33%.
func tenEqualStakes() map[int64]int64 {
	s := map[int64]int64{}
	for id := int64(1); id <= 10; id++ {
		s[id] = 1000
	}
	return s
}

func TestMonadAllValidators(t *testing.T) {
	fakeMonadRPC(t, tenEqualStakes(), nil)
	if nc, err := Monad(); err != nil || nc != 4 {
		t.Fatalf("got %d, %v; want 4", nc, err)
	}
}

func TestMonadRetriesRateLimitedCalls(t *testing.T) {
	// Validator 3 is rate limited twice, then answers.
	fakeMonadRPC(t, tenEqualStakes(), func(id int64, attempt int) bool { return id == 3 && attempt <= 2 })
	if nc, err := Monad(); err != nil || nc != 4 {
		t.Fatalf("got %d, %v; want 4", nc, err)
	}
}

// The old code skipped validators whose call failed and computed the
// coefficient from the rest, recording values like 2 instead of ~26.
func TestMonadRefusesPartialValidatorSet(t *testing.T) {
	fakeMonadRPC(t, tenEqualStakes(), func(id int64, _ int) bool { return id > 2 })
	nc, err := Monad()
	if err == nil {
		t.Fatalf("got nc=%d with no error; want an error instead of a partial-set coefficient", nc)
	}
	if !strings.Contains(err.Error(), "partial") {
		t.Fatalf("error should say why: %v", err)
	}
}
