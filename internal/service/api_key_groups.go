package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"fanapi/internal/db"
	"fanapi/internal/model"

	"xorm.io/xorm"
)

type KeyLimits struct {
	CreditLimit int64      `json:"credit_limit" binding:"min=0"`
	ExpiresAt   *time.Time `json:"expires_at"`
}

type APIKeyModelGroupView struct {
	ID       int64             `json:"id"`
	APIKeyID int64             `json:"api_key_id"`
	GroupID  int64             `json:"group_id"`
	Priority int               `json:"priority"`
	Group    ModelGroupSummary `json:"group"`
}

type apiKeyGroupProviderState struct {
	GroupID        int64 `xorm:"group_id"`
	ProviderID     int64 `xorm:"provider_id"`
	ProviderActive bool  `xorm:"provider_active"`
	GroupActive    bool  `xorm:"group_active"`
}

func validateDisabledProviderBindings(current, requested []apiKeyGroupProviderState) error {
	disabledProviders := make(map[int64]struct{})
	for _, state := range current {
		if !state.ProviderActive {
			disabledProviders[state.ProviderID] = struct{}{}
		}
	}
	for _, state := range requested {
		if !state.ProviderActive {
			disabledProviders[state.ProviderID] = struct{}{}
		}
	}
	for providerID := range disabledProviders {
		currentIDs := providerGroupSequence(current, providerID)
		requestedIDs := providerGroupSequence(requested, providerID)
		if len(currentIDs) != len(requestedIDs) {
			return fmt.Errorf("bindings for disabled model provider %d must remain unchanged", providerID)
		}
		for index := range currentIDs {
			if currentIDs[index] != requestedIDs[index] {
				return fmt.Errorf("bindings for disabled model provider %d must remain unchanged", providerID)
			}
		}
	}
	return nil
}

func providerGroupSequence(states []apiKeyGroupProviderState, providerID int64) []int64 {
	ids := make([]int64, 0)
	for _, state := range states {
		if state.ProviderID == providerID {
			ids = append(ids, state.GroupID)
		}
	}
	return ids
}

func validateAPIKeyGroupSelection(groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return fmt.Errorf("at least one model group is required")
	}
	return nil
}

func ListAvailableAPIKeyModelGroups(ctx context.Context) ([]ModelGroupSummary, error) {
	groups, err := ListModelGroups(ctx, false)
	if err != nil {
		return nil, err
	}
	if err := enrichModelGroupOfficialDiscounts(ctx, groups); err != nil {
		return nil, err
	}
	return groups, nil
}

func ListAPIKeyModelGroups(ctx context.Context, userID, keyID int64) ([]APIKeyModelGroupView, error) {
	if !apiKeyBelongsToUser(keyID, userID) {
		return nil, fmt.Errorf("api key not found")
	}
	var bindings []model.APIKeyModelGroup
	if err := db.Engine.Where("api_key_id = ?", keyID).Asc("priority").Asc("id").Find(&bindings); err != nil {
		return nil, err
	}
	groups, err := ListModelGroups(ctx, true)
	if err != nil {
		return nil, err
	}
	groupMap := make(map[int64]ModelGroupSummary, len(groups))
	for _, group := range groups {
		groupMap[group.ID] = group
	}
	selectedGroups := make([]ModelGroupSummary, 0, len(bindings))
	selectedBindings := make([]model.APIKeyModelGroup, 0, len(bindings))
	for _, binding := range bindings {
		group, exists := groupMap[binding.GroupID]
		if !exists || !group.IsActive {
			continue
		}
		selectedGroups = append(selectedGroups, group)
		selectedBindings = append(selectedBindings, binding)
	}
	if err := enrichModelGroupOfficialDiscounts(ctx, selectedGroups); err != nil {
		return nil, err
	}
	result := make([]APIKeyModelGroupView, 0, len(selectedGroups))
	for index, group := range selectedGroups {
		binding := selectedBindings[index]
		result = append(result, APIKeyModelGroupView{
			ID: binding.ID, APIKeyID: binding.APIKeyID, GroupID: binding.GroupID,
			Priority: binding.Priority, Group: group,
		})
	}
	return result, nil
}

// ListUserKeyGroups enriches each distinct bound group once for the entire account.
func ListUserKeyGroups(ctx context.Context, userID int64) (map[int64][]APIKeyModelGroupView, error) {
	var bindings []model.APIKeyModelGroup
	err := db.Engine.Context(ctx).SQL(`SELECT b.* FROM api_key_model_groups b JOIN api_keys k ON k.id=b.api_key_id WHERE k.user_id=? ORDER BY b.api_key_id,b.priority,b.id`, userID).Find(&bindings)
	result := make(map[int64][]APIKeyModelGroupView)
	if err != nil || len(bindings) == 0 {
		return result, err
	}
	groups, err := ListModelGroups(ctx, true)
	if err != nil {
		return nil, err
	}
	wanted := map[int64]bool{}
	for _, b := range bindings {
		wanted[b.GroupID] = true
	}
	selected := groups[:0]
	for _, g := range groups {
		if wanted[g.ID] && g.IsActive {
			selected = append(selected, g)
		}
	}
	if err := enrichModelGroupOfficialDiscounts(ctx, selected); err != nil {
		return nil, err
	}
	byID := map[int64]ModelGroupSummary{}
	for _, g := range selected {
		byID[g.ID] = g
	}
	for _, b := range bindings {
		if g, ok := byID[b.GroupID]; ok {
			result[b.APIKeyID] = append(result[b.APIKeyID], APIKeyModelGroupView{ID: b.ID, APIKeyID: b.APIKeyID, GroupID: b.GroupID, Priority: b.Priority, Group: g})
		}
	}
	return result, nil
}

func ReplaceAPIKeyModelGroups(ctx context.Context, userID, keyID int64, groupIDs []int64, limits ...*KeyLimits) error {
	if err := validateAPIKeyGroupSelection(groupIDs); err != nil {
		return err
	}
	bindings := make([]model.APIKeyModelGroup, len(groupIDs))
	for i, groupID := range groupIDs {
		bindings[i] = model.APIKeyModelGroup{APIKeyID: keyID, GroupID: groupID}
	}
	normalized, err := normalizeModelGroupPriorities(bindings)
	if err != nil {
		return err
	}
	session := db.Engine.NewSession()
	defer session.Close()
	if err := session.Begin(); err != nil {
		return err
	}
	rollback := func(err error) error {
		_ = session.Rollback()
		return err
	}
	found, err := session.Where("id = ? AND user_id = ?", keyID, userID).Get(new(model.APIKey))
	if err != nil {
		return rollback(err)
	}
	if !found {
		return rollback(fmt.Errorf("api key not found"))
	}
	if len(limits) > 0 && limits[0] != nil {
		if _, err := session.Exec("UPDATE api_keys SET credit_limit=?, expires_at=? WHERE id=? AND user_id=?", limits[0].CreditLimit, limits[0].ExpiresAt, keyID, userID); err != nil {
			return rollback(err)
		}
	}
	current, err := loadAPIKeyGroupProviderStates(session, keyID)
	if err != nil {
		return rollback(err)
	}
	requested, err := loadRequestedGroupProviderStates(session, groupIDs)
	if err != nil {
		return rollback(err)
	}
	// An editor opened before a group was disabled may still submit its ID.
	// Drop it rather than making an unrelated active selection impossible.
	activeRequested := requested[:0]
	normalized = normalized[:0]
	for _, state := range requested {
		if state.GroupActive {
			activeRequested = append(activeRequested, state)
			normalized = append(normalized, model.APIKeyModelGroup{APIKeyID: keyID, GroupID: state.GroupID, Priority: len(normalized) + 1})
		}
	}
	requested = activeRequested
	if len(requested) == 0 {
		return rollback(fmt.Errorf("所选分组已停用，请重新选择可用分组"))
	}
	activeCurrent := current[:0]
	for _, state := range current {
		if state.GroupActive {
			activeCurrent = append(activeCurrent, state)
		}
	}
	current = activeCurrent
	if err := validateDisabledProviderBindings(current, requested); err != nil {
		return rollback(err)
	}
	for _, state := range requested {
		if state.ProviderActive && !state.GroupActive {
			return rollback(fmt.Errorf("one or more model groups are missing or inactive"))
		}
	}
	if _, err := session.Where("api_key_id = ?", keyID).Delete(new(model.APIKeyModelGroup)); err != nil {
		return rollback(err)
	}
	for _, binding := range normalized {
		if _, err := session.Insert(&binding); err != nil {
			return rollback(err)
		}
	}
	if err := session.Commit(); err != nil {
		return err
	}
	InvalidateModelGroupRouteCache(keyID)
	if len(limits) > 0 && limits[0] != nil {
		InvalidateAPIKeyHotCache()
	}
	return nil
}

func loadAPIKeyGroupProviderStates(session *xorm.Session, keyID int64) ([]apiKeyGroupProviderState, error) {
	states := make([]apiKeyGroupProviderState, 0)
	err := session.Table("api_key_model_groups").Alias("akmg").
		Select("akmg.group_id AS group_id, mg.model_provider_id AS provider_id, mp.is_active AS provider_active, mg.is_active AS group_active").
		Join("INNER", "model_groups mg", "mg.id = akmg.group_id").
		Join("INNER", "model_providers mp", "mp.id = mg.model_provider_id").
		Where("akmg.api_key_id = ?", keyID).
		OrderBy("akmg.priority ASC, akmg.id ASC").Find(&states)
	return states, err
}

func loadRequestedGroupProviderStates(session *xorm.Session, groupIDs []int64) ([]apiKeyGroupProviderState, error) {
	var rows []apiKeyGroupProviderState
	if len(groupIDs) == 0 {
		return rows, nil
	}
	args := make([]interface{}, len(groupIDs))
	for i, id := range groupIDs {
		args[i] = id
	}
	// Explicit PostgreSQL locking: xorm's ForUpdate helper only supports MySQL.
	query := "SELECT mg.id AS group_id, mg.model_provider_id AS provider_id, mp.is_active AS provider_active, mg.is_active AS group_active FROM model_groups mg INNER JOIN model_providers mp ON mp.id = mg.model_provider_id WHERE mg.id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(groupIDs)), ",") + ") ORDER BY mg.id FOR UPDATE OF mg"
	if err := session.SQL(query, args...).Find(&rows); err != nil {
		return nil, err
	}
	if len(rows) != len(groupIDs) {
		return nil, fmt.Errorf("one or more model groups are missing")
	}
	byID := make(map[int64]apiKeyGroupProviderState, len(rows))
	for _, row := range rows {
		byID[row.GroupID] = row
	}
	ordered := make([]apiKeyGroupProviderState, 0, len(groupIDs))
	for _, groupID := range groupIDs {
		state, exists := byID[groupID]
		if !exists {
			return nil, fmt.Errorf("model group %d is missing", groupID)
		}
		ordered = append(ordered, state)
	}
	return ordered, nil
}

func LoadAPIKeyModelGroupBindings(ctx context.Context, keyID int64) ([]model.APIKeyModelGroup, error) {
	_ = ctx
	var bindings []model.APIKeyModelGroup
	err := db.Engine.Where("api_key_id = ?", keyID).Asc("priority").Asc("id").Find(&bindings)
	return bindings, err
}

func CreateAPIKeyWithGroups(ctx context.Context, userID int64, name string, groupIDs []int64, secret string, limits ...*KeyLimits) (string, error) {
	if err := validateAPIKeyGroupSelection(groupIDs); err != nil {
		return "", err
	}
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("api key name is required")
	}
	bindings := make([]model.APIKeyModelGroup, len(groupIDs))
	for i, groupID := range groupIDs {
		bindings[i] = model.APIKeyModelGroup{GroupID: groupID}
	}
	normalized, err := normalizeModelGroupPriorities(bindings)
	if err != nil {
		return "", err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	rawHex := hex.EncodeToString(raw)
	hash := sha256.Sum256([]byte(rawHex))
	rawKeyEnc, err := encryptAPIKey(rawHex, secret)
	if err != nil {
		return "", err
	}
	apiKey := &model.APIKey{UserID: userID, KeyHash: hex.EncodeToString(hash[:]), RawKeyEnc: rawKeyEnc, Name: strings.TrimSpace(name), KeyType: "", IsActive: true}
	session := db.Engine.NewSession()
	defer session.Close()
	if err := session.Begin(); err != nil {
		return "", err
	}
	rollback := func(err error) (string, error) {
		_ = session.Rollback()
		return "", err
	}
	states, err := loadRequestedGroupProviderStates(session, groupIDs)
	if err != nil {
		return rollback(err)
	}
	for _, state := range states {
		if !state.ProviderActive || !state.GroupActive {
			return rollback(fmt.Errorf("one or more model groups or providers are inactive"))
		}
	}
	if len(limits) > 0 && limits[0] != nil {
		apiKey.CreditLimit = limits[0].CreditLimit
		apiKey.ExpiresAt = limits[0].ExpiresAt
	}
	if _, err := session.Insert(apiKey); err != nil {
		return rollback(err)
	}
	for i := range normalized {
		normalized[i].APIKeyID = apiKey.ID
		if _, err := session.Insert(&normalized[i]); err != nil {
			return rollback(err)
		}
	}
	if err := session.Commit(); err != nil {
		return "", err
	}
	return rawHex, nil
}

func apiKeyBelongsToUser(keyID, userID int64) bool {
	if keyID <= 0 || userID <= 0 {
		return false
	}
	found, _ := db.Engine.Where("id = ? AND user_id = ?", keyID, userID).Get(new(model.APIKey))
	return found
}
