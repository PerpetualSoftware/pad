package idspace

import "strconv"

const (
	// RedisSeqShift is the bit width reserved for the per-generation Redis
	// sequence counter in a composed client-visible ID (gen<<RedisSeqShift | n).
	RedisSeqShift = 31

	// RedisMaxSeq is the largest sequence value that fits in RedisSeqShift bits
	// (2^31 - 1 = 2147483647). When a Redis sequence counter reaches this limit,
	// the publish script deletes it so the next INCR returns 1 and rotates the
	// generation.
	RedisMaxSeq = 1<<RedisSeqShift - 1 // 2147483647

	// RedisMaxGeneration is the largest 32-bit generation that fits in an int64
	// when shifted left by RedisSeqShift (2^32 - 1 = 4294967295).
	// ComposeRedisID(RedisMaxGeneration, RedisMaxSeq) is exactly math.MaxInt64.
	RedisMaxGeneration = 1<<32 - 1 // 4294967295
)

// ComposeRedisID packs a generation and sequence counter into a single int64
// client-visible SSE event ID (gen<<31 | n). The largest composed value,
// ComposeRedisID(RedisMaxGeneration, RedisMaxSeq), is exactly math.MaxInt64.
func ComposeRedisID(gen, n int64) int64 { return gen<<RedisSeqShift | n }

// ClampGenerationSeed forces a unix-seconds clock reading into the positive
// 32-bit integer range [1, RedisMaxGeneration] accepted by both Redis publish
// scripts and receivers.
//
// A broken host clock reporting zero or a negative second is clamped to "1"
// rather than producing an unparseable generation on the wire; a far-future
// clock is clamped to RedisMaxGeneration so the shifted composition never
// overflows int64. Unix seconds stay below RedisMaxGeneration until 2106.
func ClampGenerationSeed(unix int64) string {
	switch {
	case unix < 1:
		return "1"
	case unix > RedisMaxGeneration:
		return strconv.FormatInt(RedisMaxGeneration, 10)
	default:
		return strconv.FormatInt(unix, 10)
	}
}
