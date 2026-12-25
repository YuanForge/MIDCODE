package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"fanapi/internal/cache"
	"fanapi/internal/db"
	"fanapi/internal/model"
	"xorm.io/builder"
)

func normalizeKeyPoolChannelIDs(ids []int64) ([]int64, error) {
	seen := make(map[int64]struct{}, len(ids))
	result := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("channel_id must be positive")
		}
		if _, ok := seen[id]; ok {
			return nil, fmt.Errorf("duplicate channel_id %d", id)
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result, nil
}

func containsInt64(ids []int64, target int64) bool {
	for _, id := range ids {
		if id == target {
			return true
		}
	}
	return false
}

func keyPoolDefaultChannelExclusionCondition(ids []int64, poolID int64) builder.Cond {
	return builder.In("channel_id", ids).And(builder.Neq{"id": poolID})
}

const (
	assignKeyFmt    = "pool:assign:%d:%d" // Redis 键格式：pool:assign:{pool_id}:{entity_id}
	exhaustedKeyFmt = "pool:exhausted:%d" // 仅用于清理旧版本遗留标记，不再写入或参与分配。
)

var (
	ErrPoolNoAvailableKeys = errors.New("pool has no available keys")
	ErrPoolAllKeysTried    = errors.New("pool keys tried")
)

type poolKeyStateError struct {
	kind error
	msg  string
}

func (e poolKeyStateError) Error() string { return e.msg }

func (e poolKeyStateError) Unwrap() error { return e.kind }

func newPoolKeyStateError(kind error, format string, args ...interface{}) error {
	return poolKeyStateError{kind: kind, msg: fmt.Sprintf(format, args...)}
}

func clearPoolAssignments(ctx context.Context, poolID int64) {
	if poolID <= 0 {
		return
	}
	invalidatePoolKeyPoolCache(poolID)
	if cache.Client == nil {
		return
	}
	pattern := fmt.Sprintf(assignKeyFmt, poolID, 0)
	pattern = strings.TrimSuffix(pattern, "0") + "*"
	iter := cache.Client.Scan(ctx, 0, pattern, 200).Iterator()
	for iter.Next(ctx) {
		cache.Client.Del(ctx, iter.Val())
	}
}

func clearPoolKeyExhaustedState(ctx context.Context, keyIDs ...int64) {
	if len(keyIDs) == 0 {
		return
	}
	redisKeys := make([]string, 0, len(keyIDs))
	seen := make(map[int64]struct{}, len(keyIDs))
	for _, keyID := range keyIDs {
		if keyID <= 0 {
			continue
		}
		if _, ok := seen[keyID]; ok {
			continue
		}
		seen[keyID] = struct{}{}
		redisKeys = append(redisKeys, fmt.Sprintf(exhaustedKeyFmt, keyID))
	}
	if len(redisKeys) > 0 {
		cache.Client.Del(ctx, redisKeys...)
	}
}

func resetPoolRuntimeState(ctx context.Context, poolID int64) error {
	if poolID <= 0 {
		return nil
	}
	var keys []model.PoolKey
	if err := db.Engine.Where("pool_id = ?", poolID).Cols("id").Find(&keys); err != nil {
		return err
	}
	keyIDs := make([]int64, 0, len(keys))
	for i := range keys {
		keyIDs = append(keyIDs, keys[i].ID)
	}
	clearPoolAssignments(ctx, poolID)
	clearPoolKeyExhaustedState(ctx, keyIDs...)
	return nil
}

func ResetPoolRuntimeState(ctx context.Context, poolID int64) error {
	return resetPoolRuntimeState(ctx, poolID)
}

func ResetPoolKeyRuntimeState(ctx context.Context, poolID int64, keyID int64) {
	clearPoolAssignments(ctx, poolID)
	clearPoolKeyExhaustedState(ctx, keyID)
}

func ResetChannelPoolRuntimeState(ctx context.Context, channelID int64) error {
	if channelID <= 0 {
		return nil
	}

	var poolIDs []int64
	if err := db.Engine.Table("key_pools").
		Where("channel_id = ?", channelID).
		Cols("id").
		Find(&poolIDs); err != nil {
		return err
	}

	for _, poolID := range poolIDs {
		if err := resetPoolRuntimeState(ctx, poolID); err != nil {
			return err
		}
	}
	return nil
}

// GetOrAssignPoolKey 返回分配给 entityID 的三方 PoolKey（Sticky Assignment）。
//
// entityID 取值规则：
//   - LLM 场景：优先使用 api_key_id，若无则使用 user_id
//   - 异步任务场景：使用 user_id
//
// 分配策略：
//  1. 若 entityID 已有分配且该 Key 仍在本池中启用 → 直接复用（保证上下文延续 / 缓存命中）
//  2. 否则按 priority ASC, id ASC 选择第一个启用的 Key 并绑定。
//
// 上游失败不改变 Key 可用状态，旧版本的耗尽标记也不再阻挡新请求。
func GetOrAssignPoolKey(ctx context.Context, poolID, entityID int64) (*model.PoolKey, error) {
	cacheKey := poolKeyCacheKey{poolID: poolID, entityID: entityID}
	if cached, ok := poolKeyHotCache.get(cacheKey); ok {
		return clonePoolKey(cached), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sfKey := itoa64(poolID) + ":" + itoa64(entityID)
	v, err, _ := poolKeyHotCache.sf.Do(sfKey, func() (interface{}, error) {
		if cached, ok := poolKeyHotCache.get(cacheKey); ok {
			return cached, nil
		}
		qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()

		// 检查号池本身是否启用
		pool := &model.KeyPool{}
		found, err := db.Engine.ID(poolID).Get(pool)
		if err != nil {
			return nil, fmt.Errorf("号池 %d: 读取失败: %w", poolID, err)
		}
		if !found {
			return nil, fmt.Errorf("号池 %d 不存在", poolID)
		}
		if !pool.IsActive {
			return nil, fmt.Errorf("号池 %d 已停用", poolID)
		}

		assignKey := fmt.Sprintf(assignKeyFmt, poolID, entityID)

		// 1. 查询当前分配
		if cache.Client != nil {
			assignedIDStr, err := cache.Client.Get(qctx, assignKey).Result()
			if err == nil {
				var assignedID int64
				fmt.Sscanf(assignedIDStr, "%d", &assignedID)

				key := &model.PoolKey{}
				found, dbErr := db.Engine.Where("id = ? AND pool_id = ? AND is_active = true", assignedID, poolID).Get(key)
				if dbErr == nil && found {
					poolKeyHotCache.set(cacheKey, *clonePoolKey(*key), poolKeyHotCacheTTL)
					return *key, nil
				}
			}
		}

		key, err := RotatePoolKeySkipping(qctx, poolID, entityID, nil)
		if err != nil {
			return nil, err
		}
		poolKeyHotCache.set(cacheKey, *clonePoolKey(*key), poolKeyHotCacheTTL)
		return *key, nil
	})
	if err != nil {
		return nil, err
	}
	return clonePoolKey(v.(model.PoolKey)), nil
}

// RotatePoolKeySkipping 只跳过当前请求已试过的 Key，不写入跨请求的失败/耗尽状态。
// 认证、限流、网关错误均可在当前请求内换 Key；下一请求仍可使用启用的 Key。
func RotatePoolKeySkipping(ctx context.Context, poolID, entityID int64, skipKeyIDs []int64) (*model.PoolKey, error) {
	invalidatePoolKeyEntityCache(poolID, entityID)
	skip := make(map[int64]bool, len(skipKeyIDs))
	for _, id := range skipKeyIDs {
		if id > 0 {
			skip[id] = true
		}
	}

	var keys []model.PoolKey
	if err := db.Engine.Where("pool_id = ? AND is_active = true", poolID).
		OrderBy("priority ASC, id ASC").Find(&keys); err != nil {
		return nil, fmt.Errorf("key pool %d: db error: %w", poolID, err)
	}
	if len(keys) == 0 {
		return nil, newPoolKeyStateError(ErrPoolNoAvailableKeys, "号池 %d 暂无可用 Key", poolID)
	}

	assignKey := fmt.Sprintf(assignKeyFmt, poolID, entityID)
	for i := range keys {
		k := &keys[i]
		if skip[k.ID] {
			continue
		}
		cache.Client.Set(ctx, assignKey, fmt.Sprintf("%d", k.ID), 0)
		return k, nil
	}
	return nil, newPoolKeyStateError(ErrPoolAllKeysTried, "号池 %d 的可用 Key 均已尝试", poolID)
}

// ---- 管理接口 ----

// ListKeyPools 返回号池列表（管理端，不过滤 is_active，软删除通过前端展示状态区分）。
// channelID > 0 时按渠道过滤，否则返回全部号池。
func ListKeyPools(ctx context.Context, channelID int64) ([]model.KeyPool, error) {
	pools := make([]model.KeyPool, 0)
	var err error
	if channelID > 0 {
		err = db.Engine.Where("id IN (SELECT key_pool_id FROM channels WHERE id = ? AND key_pool_id > 0)", channelID).OrderBy("id DESC").Find(&pools)
	} else {
		err = db.Engine.OrderBy("id DESC").Find(&pools)
	}
	return pools, err
}

// CreateKeyPool 创建一个新号池。
func CreateKeyPool(ctx context.Context, pool *model.KeyPool) error {
	sess := db.Engine.NewSession().Context(ctx)
	defer sess.Close()
	if err := sess.Begin(); err != nil {
		return err
	}
	rollback := true
	defer func() {
		if rollback {
			_ = sess.Rollback()
		}
	}()
	if pool.ChannelID != nil {
		found, err := sess.ID(*pool.ChannelID).Exist(new(model.Channel))
		if err != nil || !found {
			return fmt.Errorf("channel %d not found", *pool.ChannelID)
		}
	}
	if _, err := sess.Insert(pool); err != nil {
		return err
	}
	if pool.ChannelID != nil {
		if _, err := sess.Where("channel_id = ? AND id <> ?", *pool.ChannelID, pool.ID).Cols("channel_id").Update(&model.KeyPool{ChannelID: nil}); err != nil {
			return err
		}
		if _, err := sess.ID(*pool.ChannelID).Cols("key_pool_id").Update(&model.Channel{KeyPoolID: pool.ID}); err != nil {
			return err
		}
	}
	if err := sess.Commit(); err != nil {
		return err
	}
	rollback = false
	if pool.ChannelID != nil {
		InvalidateChannelCache(ctx, *pool.ChannelID)
	}
	clearPoolAssignments(ctx, pool.ID)
	return nil
}

func ReplaceKeyPoolChannels(ctx context.Context, poolID int64, channelIDs []int64) error {
	ids, err := normalizeKeyPoolChannelIDs(channelIDs)
	if err != nil {
		return err
	}
	sess := db.Engine.NewSession().Context(ctx)
	defer sess.Close()
	if err := sess.Begin(); err != nil {
		return err
	}
	rollback := true
	defer func() {
		if rollback {
			_ = sess.Rollback()
		}
	}()
	var pool model.KeyPool
	found, err := sess.ID(poolID).Get(&pool)
	if err != nil || !found {
		return fmt.Errorf("key pool %d not found", poolID)
	}
	var previous []model.Channel
	if err = sess.Where("key_pool_id = ?", poolID).Cols("id").Find(&previous); err != nil {
		return err
	}
	if _, err = sess.Where("key_pool_id = ?", poolID).Cols("key_pool_id").Update(&model.Channel{KeyPoolID: 0}); err != nil {
		return err
	}
	if len(ids) > 0 {
		var channels []model.Channel
		if err = sess.In("id", ids).Find(&channels); err != nil {
			return err
		}
		if len(channels) != len(ids) {
			return fmt.Errorf("one or more channels not found")
		}
		if _, err = sess.In("id", ids).Cols("key_pool_id").Update(&model.Channel{KeyPoolID: poolID}); err != nil {
			return err
		}
		if _, err = sess.Where(keyPoolDefaultChannelExclusionCondition(ids, poolID)).Cols("channel_id").Update(&model.KeyPool{ChannelID: nil}); err != nil {
			return err
		}
	}
	var defaultChannel int64
	if pool.ChannelID != nil {
		defaultChannel = *pool.ChannelID
	}
	if defaultChannel <= 0 || !containsInt64(ids, defaultChannel) {
		if len(ids) > 0 {
			defaultChannel = ids[0]
		} else {
			defaultChannel = 0
		}
	}
	if defaultChannel > 0 {
		if _, err = sess.ID(poolID).Cols("channel_id").Update(&model.KeyPool{ChannelID: &defaultChannel}); err != nil {
			return err
		}
	} else if _, err = sess.ID(poolID).Cols("channel_id").Update(&model.KeyPool{ChannelID: nil}); err != nil {
		return err
	}
	if err = sess.Commit(); err != nil {
		return err
	}
	rollback = false
	affected := make(map[int64]struct{}, len(previous)+len(ids))
	for _, channel := range previous {
		affected[channel.ID] = struct{}{}
	}
	for _, id := range ids {
		affected[id] = struct{}{}
	}
	for id := range affected {
		InvalidateChannelCache(ctx, id)
	}
	return nil
}

// ToggleKeyPool 切换号池启用/停用状态。
func ToggleKeyPool(ctx context.Context, poolID int64) error {
	pool := &model.KeyPool{}
	found, err := db.Engine.ID(poolID).Get(pool)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("号池 %d 不存在", poolID)
	}
	_, err = db.Engine.ID(poolID).Cols("is_active").Update(&model.KeyPool{IsActive: !pool.IsActive})
	if err == nil {
		_ = resetPoolRuntimeState(ctx, poolID)
	}
	return err
}

// DeleteKeyPool 删除号池及其所有 Key。
func DeleteKeyPool(ctx context.Context, poolID int64) error {
	count, err := db.Engine.Where("key_pool_id = ?", poolID).Count(new(model.Channel))
	if err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("key pool %d is still bound to %d channel(s)", poolID, count)
	}
	_ = resetPoolRuntimeState(ctx, poolID)
	if _, err := db.Engine.Where("pool_id = ?", poolID).Delete(&model.PoolKey{}); err != nil {
		return err
	}
	_, err = db.Engine.ID(poolID).Delete(&model.KeyPool{})
	return err
}

// ListPoolKeys 返回号池内所有 Key（含排序，供管理界面展示）。
func ListPoolKeys(ctx context.Context, poolID int64) ([]model.PoolKey, error) {
	keys := make([]model.PoolKey, 0)
	err := db.Engine.Where("pool_id = ?", poolID).OrderBy("priority ASC, id DESC").Find(&keys)
	return keys, err
}

// AddPoolKey 向号池添加一个三方 Key。
func AddPoolKey(ctx context.Context, key *model.PoolKey) error {
	_, err := db.Engine.Insert(key)
	if err == nil {
		clearPoolAssignments(ctx, key.PoolID)
		clearPoolKeyExhaustedState(ctx, key.ID)
	}
	return err
}

// RemovePoolKey 删除号池中的一个 Key。
func RemovePoolKey(ctx context.Context, keyID int64) error {
	var key model.PoolKey
	found, err := db.Engine.ID(keyID).Cols("id", "pool_id").Get(&key)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	_, err = db.Engine.ID(keyID).Delete(&model.PoolKey{})
	if err == nil {
		clearPoolAssignments(ctx, key.PoolID)
		clearPoolKeyExhaustedState(ctx, keyID)
	}
	return err
}
