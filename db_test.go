package main

import (
	"path/filepath"
	"testing"
)

func TestGetLatestNCValues(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "nc_history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if got, err := GetLatestNCValues(db); err != nil || len(got) != 0 {
		t.Fatalf("empty db: got %v, %v", got, err)
	}

	snapshots := [][]JsonResponse{
		{{ChainToken: "SOL", ChainName: "Solana", NakaCoCurrVal: 10}, {ChainToken: "SUI", ChainName: "Sui Protocol", NakaCoCurrVal: 0}},
		// A later snapshot that no longer includes SUI (e.g. its fetch failed).
		{{ChainToken: "SOL", ChainName: "Solana", NakaCoCurrVal: 6}},
	}
	for _, s := range snapshots {
		if err := SaveNCSnapshot(db, s); err != nil {
			t.Fatal(err)
		}
	}

	got, err := GetLatestNCValues(db)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"SOL": 6, "SUI": 0}
	if len(got) != len(want) || got["SOL"] != want["SOL"] || got["SUI"] != want["SUI"] {
		t.Fatalf("got %v, want %v", got, want)
	}
}
