package chains

import "testing"

func TestPlaceSolanaValidators(t *testing.T) {
	identities := []string{
		"cb1", "cb2", "tri1", "phantom", "pso1", "fd1", "fd2", "p2pA", "p2pB",
		"bam1", "bam2", "rpcAd", "mrgnVanity", "anon",
	}
	overrides := map[string]string{"cb1": "Coinbase"}
	meta := map[string]solanaValidatorMeta{
		"cb2":     {Operator: "Coinbase", Verified: true},
		"tri1":    {Operator: "Triton"},
		"phantom": {Operator: "Triton", Name: "Phantom Validator"},
		"fd1":     {Name: "Firedancer Development"},
		"p2pA":    {Operator: "P2P"},
		"bam1":    {Name: "4BLOCK 0% Fee + Jito All MEV"},
		"bam2":    {Name: "Grassets Tech | Jito-BAM | IBRL"},
		"rpcAd":   {Name: "Stakeconomy Jito MEV + Triton.One"},
	}
	clusters := []solanaCluster{
		// Shares a withdrawer with a Triton-labelled validator.
		{Name: "pSo1anchor", Members: []string{"pso1", "phantom"}},
		{Name: "Firedancer Development", Members: []string{"fd1", "fd2", "unstaked"}},
		{Name: "P2P", Members: []string{"p2pA", "p2pB"}},
	}

	want := map[string]solanaPlacement{
		"cb1":        {Entity: "Coinbase", GroupedBy: groupedByOverride, Verified: true},
		"cb2":        {Entity: "Coinbase", GroupedBy: groupedByMarinade, Verified: true},
		"tri1":       {Entity: "Triton", GroupedBy: groupedByMarinade},
		"phantom":    {Entity: "Triton", GroupedBy: groupedByMarinade},
		"pso1":       {Entity: "pSo1anchor", GroupedBy: groupedBySolstack},
		"fd1":        {Entity: "Firedancer Development", GroupedBy: groupedBySolstack},
		"fd2":        {Entity: "Firedancer Development", GroupedBy: groupedBySolstack},
		"p2pA":       {Entity: "P2P", GroupedBy: groupedByMarinade},
		"p2pB":       {Entity: "P2P", GroupedBy: groupedBySolstack},
		"bam1":       {Entity: "4BLOCK 0% Fee + Jito All MEV", GroupedBy: groupedByName},
		"bam2":       {Entity: "Grassets Tech", GroupedBy: groupedByName},
		"rpcAd":      {Entity: "Stakeconomy Jito MEV + Triton.One", GroupedBy: groupedByName},
		"mrgnVanity": {Entity: "mrgn", GroupedBy: groupedByName},
		"anon":       {Entity: "anon", GroupedBy: groupedByIdentity},
	}

	got := placeSolanaValidators(identities, overrides, meta, clusters)
	if _, ok := got["unstaked"]; ok {
		t.Errorf("unstaked cluster member was placed")
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: got %+v, want %+v", id, got[id], w)
		}
	}
}

func TestMarinadeValidatorMeta(t *testing.T) {
	name, private := "Unnamed", marinadePrivateOperator
	running, done := 0.5, 0.01
	end := "2026-09-21T00:00:00Z"

	v := marinadeValidator{
		InfoName: &name,
		Operator: &private,
		Verified: true,
		EpochStats: []marinadeEpochStat{
			{SkipRate: &running},
			{SkipRate: &done, EpochEndAt: &end},
		},
	}

	m := v.meta()
	if m.Operator != "" {
		t.Errorf("Private operator should be ignored, got %q", m.Operator)
	}
	if m.SkipRate != done {
		t.Errorf("skip rate should come from the last completed epoch: got %v, want %v", m.SkipRate, done)
	}
}

func TestOperatorsToExceed(t *testing.T) {
	stakes := []uint64{40, 30, 20, 10}
	for _, tc := range []struct {
		frac float64
		want int
	}{{0.20, 1}, {1.0 / 3, 1}, {0.40, 2}, {0.70, 3}} {
		if got := operatorsToExceed(stakes, 100, tc.frac); got != tc.want {
			t.Errorf("frac %.2f: got %d, want %d", tc.frac, got, tc.want)
		}
	}
}
