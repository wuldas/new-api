package model

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func leaseTestChannel(keys ...string) *Channel {
	joined := ""
	for i, key := range keys {
		if i > 0 {
			joined += "\n"
		}
		joined += key
	}
	return &Channel{
		Id:  9001,
		Key: joined,
		ChannelInfo: ChannelInfo{
			IsMultiKey:   true,
			MultiKeySize: len(keys),
			MultiKeyMode: constant.MultiKeyModeLease,
		},
	}
}

func leaseKeyIndex(t *testing.T, channel *Channel, userId int) int {
	t.Helper()
	key, index, apiErr := channel.GetNextEnabledKeyForUser(userId)
	require.Nil(t, apiErr)
	require.Equal(t, channel.GetKeys()[index], key)
	return index
}

func TestMultiKeyLeaseKeepsUserOnSameKey(t *testing.T) {
	useUserCacheMiniRedis(t)
	channel := leaseTestChannel("one", "two", "three")

	first := leaseKeyIndex(t, channel, 1)
	for range 20 {
		assert.Equal(t, first, leaseKeyIndex(t, channel, 1))
	}
	// A second user never doubles up on a key while a free one remains.
	assert.NotEqual(t, first, leaseKeyIndex(t, channel, 2))
}

func TestMultiKeyLeaseSharesKeysEvenly(t *testing.T) {
	useUserCacheMiniRedis(t)
	channel := leaseTestChannel("one", "two", "three")

	assigned := make(map[int]int, 7)
	for userId := 1; userId <= 7; userId++ {
		assigned[userId] = leaseKeyIndex(t, channel, userId)
	}
	perKey := make(map[int]int, 3)
	for _, index := range assigned {
		perKey[index]++
	}
	require.Len(t, perKey, 3)
	// Seven users over three keys share as evenly as integers allow.
	for index, count := range perKey {
		assert.GreaterOrEqual(t, count, 2, "key %d", index)
		assert.LessOrEqual(t, count, 3, "key %d", index)
	}
	// Sharing a key does not move a user off it.
	for userId, index := range assigned {
		assert.Equal(t, index, leaseKeyIndex(t, channel, userId))
	}
}

func TestMultiKeyLeaseLeavesDisabledKey(t *testing.T) {
	useUserCacheMiniRedis(t)
	channel := leaseTestChannel("one", "two", "three")

	held := leaseKeyIndex(t, channel, 1)
	channel.ChannelInfo.MultiKeyStatusList = map[int]int{held: common.ChannelStatusAutoDisabled}

	moved := leaseKeyIndex(t, channel, 1)
	assert.NotEqual(t, held, moved)
	assert.Equal(t, common.ChannelStatusEnabled, channel.keyStatus(moved))
}

func TestMultiKeyLeaseReassignsAfterExpiry(t *testing.T) {
	useUserCacheMiniRedis(t)
	channel := leaseTestChannel("one", "two", "three")
	keys := channel.GetKeys()
	now := common.GetTimestamp()

	held := leaseKeyIndex(t, channel, 1)
	heldLeaseKey := multiKeyLeaseKeyKey(channel.Id, multiKeyFingerprint(keys[held]))

	// The lease of user 1 runs out, and meanwhile its key becomes the busiest.
	require.NoError(t, common.RDB.ZAdd(context.Background(), heldLeaseKey, &redis.Z{
		Score:  float64(now - 1),
		Member: "1",
	}).Err())
	for _, other := range []string{"2", "3", "4"} {
		require.NoError(t, common.RDB.ZAdd(context.Background(), heldLeaseKey, &redis.Z{
			Score:  float64(now + 600),
			Member: other,
		}).Err())
	}

	// User 1 is leased again by load instead of being pinned to its dead lease.
	reassigned := leaseKeyIndex(t, channel, 1)
	assert.NotEqual(t, held, reassigned)
	assert.Equal(t, reassigned, leaseKeyIndex(t, channel, 1))
}

func TestMultiKeyLeaseFreesExpiredKey(t *testing.T) {
	useUserCacheMiniRedis(t)
	channel := leaseTestChannel("one", "two", "three")
	keys := channel.GetKeys()

	held := leaseKeyIndex(t, channel, 1)
	leaseKeyIndex(t, channel, 2)
	leaseKeyIndex(t, channel, 3)

	// An expired lease no longer occupies its key, so the next user takes it.
	require.NoError(t, common.RDB.ZAdd(context.Background(),
		multiKeyLeaseKeyKey(channel.Id, multiKeyFingerprint(keys[held])), &redis.Z{
			Score:  float64(common.GetTimestamp() - 1),
			Member: "1",
		}).Err())
	assert.Equal(t, held, leaseKeyIndex(t, channel, 4))
}

func TestMultiKeyLeaseFollowsKeyContent(t *testing.T) {
	useUserCacheMiniRedis(t)
	channel := leaseTestChannel("one", "two", "three")

	held := leaseKeyIndex(t, channel, 1)
	heldKey := channel.GetKeys()[held]
	// Appending a key keeps every existing lease on its key.
	channel.Key += "\nfour"
	channel.ChannelInfo.MultiKeySize = 4
	assert.Equal(t, held, leaseKeyIndex(t, channel, 1))

	// Replacing the held key invalidates its lease: the user moves to a key of
	// the pool as it is now, and stays there.
	keys := channel.GetKeys()
	keys[held] = "replaced"
	channel.Key = strings.Join(keys, "\n")

	reassigned := leaseKeyIndex(t, channel, 1)
	assert.NotEqual(t, heldKey, channel.GetKeys()[reassigned])
	assert.Equal(t, reassigned, leaseKeyIndex(t, channel, 1))
}

func TestMultiKeyLeaseWithoutRedisStaysAvailable(t *testing.T) {
	channel := leaseTestChannel("one", "two", "three")

	key, index, apiErr := channel.GetNextEnabledKeyForUser(1)
	require.Nil(t, apiErr)
	assert.Contains(t, []string{"one", "two", "three"}, key)
	assert.Equal(t, channel.GetKeys()[index], key)
}

func TestNormalizeMultiKeyLeaseSeconds(t *testing.T) {
	for _, tc := range []struct {
		input    int
		expected int
	}{
		{0, defaultMultiKeyLeaseSeconds},
		{-5, defaultMultiKeyLeaseSeconds},
		{1, minMultiKeyLeaseSeconds},
		{900, 900},
		{maxMultiKeyLeaseSeconds + 1, maxMultiKeyLeaseSeconds},
	} {
		assert.Equal(t, tc.expected, NormalizeMultiKeyLeaseSeconds(tc.input), "input %d", tc.input)
	}
}
