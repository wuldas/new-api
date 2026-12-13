package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
)

const (
	defaultMultiKeyLeaseSeconds = 600
	minMultiKeyLeaseSeconds     = 60
	maxMultiKeyLeaseSeconds     = 86400
)

// NormalizeMultiKeyLeaseSeconds bounds a configured lease duration, falling
// back to the default when the channel leaves it unset.
func NormalizeMultiKeyLeaseSeconds(seconds int) int {
	if seconds <= 0 {
		return defaultMultiKeyLeaseSeconds
	}
	return min(max(seconds, minMultiKeyLeaseSeconds), maxMultiKeyLeaseSeconds)
}

// A lease binds a user to one key of a channel until it expires, so that the
// upstream sees a stable client identity instead of a new credential on every
// request. Leases are keyed by a fingerprint of the key string rather than by
// its index, so editing the key list only invalidates the leases of the keys
// that actually changed. Every key of a channel shares one Redis hash tag, so
// the script below stays in a single slot on sharded Redis.
func multiKeyLeaseUserKey(channelId int) string {
	return fmt.Sprintf("channel:key_lease:{%d}:user", channelId)
}

func multiKeyLeaseKeyKey(channelId int, fingerprint string) string {
	return fmt.Sprintf("channel:key_lease:{%d}:key:%s", channelId, fingerprint)
}

func multiKeyFingerprint(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

// KEYS[1] is the user -> fingerprint hash; KEYS[2..n] are the per-fingerprint
// lease sets of the candidate keys, in the order of ARGV[5..n]. A member's
// score is the unix second its lease expires. Returns the 1-based position of
// the candidate holding the user's lease.
const multiKeyLeaseScript = `
local userId = ARGV[1]
local expiresAt = ARGV[2]
local now = ARGV[3]
local ttl = ARGV[4]

local held = redis.call('HGET', KEYS[1], userId)
if held then
  for i = 5, #ARGV do
    if ARGV[i] == held then
      local heldKey = KEYS[i - 3]
      local score = redis.call('ZSCORE', heldKey, userId)
      if score and tonumber(score) > tonumber(now) then
        redis.call('ZADD', heldKey, expiresAt, userId)
        redis.call('EXPIRE', heldKey, ttl)
        redis.call('EXPIRE', KEYS[1], ttl)
        return i - 4
      end
      redis.call('ZREM', heldKey, userId)
      break
    end
  end
  redis.call('HDEL', KEYS[1], userId)
end

local chosen = 0
local chosenCount = 0
for i = 5, #ARGV do
  local candidateKey = KEYS[i - 3]
  redis.call('ZREMRANGEBYSCORE', candidateKey, '-inf', now)
  local count = redis.call('ZCARD', candidateKey)
  if chosen == 0 or count < chosenCount then
    chosen = i - 4
    chosenCount = count
  end
end

redis.call('ZADD', KEYS[chosen + 1], expiresAt, userId)
redis.call('EXPIRE', KEYS[chosen + 1], ttl)
redis.call('HSET', KEYS[1], userId, ARGV[chosen + 4])
redis.call('EXPIRE', KEYS[1], ttl)
return chosen
`

// GetNextEnabledKeyForUser picks the key of a request made by the given user.
// In lease mode the user keeps the same key until the lease expires, and a new
// lease goes to the enabled key holding the fewest active leases, so users
// beyond the key count share keys as evenly as possible. Requests without a
// user, channels in another mode and installations without Redis fall back to
// GetNextEnabledKey.
func (channel *Channel) GetNextEnabledKeyForUser(userId int) (string, int, *types.NewAPIError) {
	if !channel.ChannelInfo.IsMultiKey ||
		channel.ChannelInfo.MultiKeyMode != constant.MultiKeyModeLease ||
		userId <= 0 ||
		!common.RedisEnabled || common.RDB == nil {
		return channel.GetNextEnabledKey()
	}

	keys := channel.GetKeys()
	if len(keys) == 0 {
		return "", 0, types.NewError(errors.New("no keys available"), types.ErrorCodeChannelNoAvailableKey)
	}
	enabledIdx := channel.enabledKeyIndexes(keys)
	if len(enabledIdx) == 0 {
		return "", 0, types.NewError(errors.New("no enabled keys"), types.ErrorCodeChannelNoAvailableKey)
	}

	idx, err := channel.leaseKeyIndex(userId, keys, enabledIdx)
	if err != nil {
		common.SysError(common.LogText("failed to lease a key of channel %d: %s", channel.Id, err.Error()))
		return channel.GetNextEnabledKey()
	}
	return keys[idx], idx, nil
}

func (channel *Channel) leaseKeyIndex(userId int, keys []string, enabledIdx []int) (int, error) {
	leaseSeconds := NormalizeMultiKeyLeaseSeconds(channel.ChannelInfo.MultiKeyLeaseSeconds)
	now := common.GetTimestamp()
	// The keys outlive every lease they hold, so a lease never outlives the
	// record that points at it.
	ttl := max(2*leaseSeconds, 3600)

	// Shuffling first lets the script break ties between equally loaded keys
	// at random while keeping the choice atomic.
	candidates := slices.Clone(enabledIdx)
	rand.Shuffle(len(candidates), func(i, j int) {
		candidates[i], candidates[j] = candidates[j], candidates[i]
	})

	redisKeys := make([]string, 0, len(candidates)+1)
	redisKeys = append(redisKeys, multiKeyLeaseUserKey(channel.Id))
	args := make([]any, 0, len(candidates)+4)
	args = append(args,
		strconv.Itoa(userId),
		strconv.FormatInt(now+int64(leaseSeconds), 10),
		strconv.FormatInt(now, 10),
		strconv.Itoa(ttl),
	)
	for _, idx := range candidates {
		fingerprint := multiKeyFingerprint(keys[idx])
		redisKeys = append(redisKeys, multiKeyLeaseKeyKey(channel.Id, fingerprint))
		args = append(args, fingerprint)
	}

	position, err := common.RDB.Eval(context.Background(), multiKeyLeaseScript, redisKeys, args...).Int()
	if err != nil {
		return 0, err
	}
	if position < 1 || position > len(candidates) {
		return 0, fmt.Errorf("unexpected lease position %d", position)
	}
	return candidates[position-1], nil
}
