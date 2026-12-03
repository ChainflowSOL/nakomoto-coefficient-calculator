package chains

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func serveEthereum(t *testing.T, status int, body string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	prev := ethereumCoefficientURL
	ethereumCoefficientURL = srv.URL
	t.Cleanup(func() { ethereumCoefficientURL = prev })
}

func TestEthereum(t *testing.T) {
	today := time.Now().UTC().Format("2006-01-02")
	old := time.Now().UTC().AddDate(0, 0, -30).Format("2006-01-02")
	ok := `{"date":"%s","operators":{"pessimistic":{"n33":4,"n50":8,"n67":15},"optimistic":{"n33":5,"n50":9,"n67":21}}}`

	tests := []struct {
		name    string
		status  int
		body    string
		want    int
		wantErr bool
	}{
		{"pessimistic one-third count", http.StatusOK, fmt.Sprintf(ok, today), 4, false},
		{"stale data", http.StatusOK, fmt.Sprintf(ok, old), 0, true},
		{"no pessimistic scenario", http.StatusOK, fmt.Sprintf(`{"date":"%s","operators":{"optimistic":{"n33":5}}}`, today), 0, true},
		{"zero count", http.StatusOK, fmt.Sprintf(`{"date":"%s","operators":{"pessimistic":{"n33":0}}}`, today), 0, true},
		{"server error", http.StatusBadGateway, "", 0, true},
		{"not json", http.StatusOK, "<html>", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			serveEthereum(t, tt.status, tt.body)
			got, err := Ethereum()
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("got %d, want %d", got, tt.want)
			}
		})
	}
}
