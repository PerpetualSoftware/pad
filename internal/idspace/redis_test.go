package idspace

import (
	"math"
	"testing"
)

func TestComposeRedisIDBounds(t *testing.T) {
	if got := ComposeRedisID(RedisMaxGeneration, RedisMaxSeq); got != math.MaxInt64 {
		t.Fatalf("ComposeRedisID(maxGen, maxSeq) = %d, want math.MaxInt64 (%d)", got, int64(math.MaxInt64))
	}
	if got := ComposeRedisID(1, 1); got != (int64(1)<<RedisSeqShift)|1 {
		t.Fatalf("ComposeRedisID(1, 1) = %d, want %d", got, (int64(1)<<RedisSeqShift)|1)
	}
}

func TestClampGenerationSeed(t *testing.T) {
	for _, tc := range []struct {
		name string
		unix int64
		want string
	}{
		{"zero", 0, "1"},
		{"negative", -86400, "1"},
		{"one", 1, "1"},
		{"ordinary", 1700000000, "1700000000"},
		{"max", RedisMaxGeneration, "4294967295"},
		{"above max", RedisMaxGeneration + 1, "4294967295"},
		{"far future", 1 << 62, "4294967295"},
	} {
		if got := ClampGenerationSeed(tc.unix); got != tc.want {
			t.Errorf("ClampGenerationSeed(%d) = %q, want %q (%s)", tc.unix, got, tc.want, tc.name)
		}
	}
}
