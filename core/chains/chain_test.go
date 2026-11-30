package chains

import (
	"strings"
	"testing"
	"time"
)

func withFetchChain(t *testing.T, f func(Token) (int, error)) {
	t.Helper()
	orig := fetchChain
	fetchChain = f
	t.Cleanup(func() { fetchChain = orig })
}

// A panicking chain must not crash the process (it used to: a nil resp in
// Pulsechain put the server into a restart loop and took the API down).
func TestSafeNewValuesRecoversPanic(t *testing.T) {
	withFetchChain(t, func(Token) (int, error) {
		var p *struct{ x int }
		return p.x, nil // nil pointer dereference
	})

	_, err := safeNewValues(PLS, time.Second)
	if err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("want panic error, got %v", err)
	}
}

func TestSafeNewValuesTimesOut(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	withFetchChain(t, func(Token) (int, error) {
		<-block
		return 1, nil
	})

	_, err := safeNewValues(PLS, 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("want timeout error, got %v", err)
	}
}

// A fetcher returning (0, nil) on empty data used to save 0 as a real value
// (Pulsechain, Sui and Celestia history all have these).
func TestSafeNewValuesRejectsZero(t *testing.T) {
	withFetchChain(t, func(Token) (int, error) { return 0, nil })

	_, err := safeNewValues(PLS, time.Second)
	if err == nil || !strings.Contains(err.Error(), "implausible") {
		t.Fatalf("want implausible-coefficient error, got %v", err)
	}
}

func TestRefreshChainStateSkipsPanickingChain(t *testing.T) {
	withFetchChain(t, func(token Token) (int, error) {
		if token == PLS {
			panic("boom")
		}
		return 7, nil
	})

	state := RefreshChainState(ChainState{})
	if _, ok := state[PLS]; ok {
		t.Fatalf("panicking chain should be skipped")
	}
	if got := state[SOL].CurrNCVal; got != 7 {
		t.Fatalf("other chains should still refresh: SOL = %d, want 7", got)
	}
}
