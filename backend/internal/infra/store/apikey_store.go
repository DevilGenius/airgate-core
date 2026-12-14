package store

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/DevilGenius/airgate-core/ent"
	entapikey "github.com/DevilGenius/airgate-core/ent/apikey"
	entgroup "github.com/DevilGenius/airgate-core/ent/group"
	"github.com/DevilGenius/airgate-core/ent/predicate"
	entuser "github.com/DevilGenius/airgate-core/ent/user"
	appapikey "github.com/DevilGenius/airgate-core/internal/app/apikey"
	"github.com/DevilGenius/airgate-core/internal/billing"
)

// APIKeyStore 使用 Ent 实现 API Key 仓储。
type APIKeyStore struct {
	db *ent.Client
}

// NewAPIKeyStore 创建 API Key 仓储。
func NewAPIKeyStore(db *ent.Client) *APIKeyStore {
	return &APIKeyStore{db: db}
}

// ListByUser 查询当前用户 API Key 列表。
func (s *APIKeyStore) ListByUser(ctx context.Context, userID int, filter appapikey.ListFilter) ([]appapikey.Key, int64, error) {
	query := s.db.APIKey.Query().
		Where(entapikey.DeletedAtIsNil(), entapikey.HasUserWith(entuser.IDEQ(userID))).
		WithUser().
		WithGroup()

	query = applyAPIKeyKeyword(query, filter.Keyword, filter.SearchScope)

	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, err
	}

	keys, err := query.
		Offset((filter.Page - 1) * filter.PageSize).
		Limit(filter.PageSize).
		Order(ent.Desc(entapikey.FieldCreatedAt)).
		All(ctx)
	if err != nil {
		return nil, 0, err
	}

	result := make([]appapikey.Key, 0, len(keys))
	for _, item := range keys {
		result = append(result, mapAPIKey(item))
	}
	return result, int64(total), nil
}

// ListAdmin 查询全局 API Key 列表。
func (s *APIKeyStore) ListAdmin(ctx context.Context, filter appapikey.ListFilter) ([]appapikey.Key, int64, error) {
	query := s.db.APIKey.Query().Where(entapikey.DeletedAtIsNil()).WithUser().WithGroup()
	if filter.UserID != nil && *filter.UserID > 0 {
		query.Where(entapikey.HasUserWith(entuser.IDEQ(*filter.UserID)))
	}
	if filter.APIKeyID != nil && *filter.APIKeyID > 0 {
		query.Where(entapikey.IDEQ(*filter.APIKeyID))
	}
	query = applyAPIKeyKeyword(query, filter.Keyword, filter.SearchScope)

	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, err
	}

	keys, err := query.
		Offset((filter.Page - 1) * filter.PageSize).
		Limit(filter.PageSize).
		Order(ent.Desc(entapikey.FieldCreatedAt)).
		All(ctx)
	if err != nil {
		return nil, 0, err
	}

	result := make([]appapikey.Key, 0, len(keys))
	for _, item := range keys {
		result = append(result, mapAPIKey(item))
	}
	return result, int64(total), nil
}

func applyAPIKeyKeyword(query *ent.APIKeyQuery, keyword string, searchScope string) *ent.APIKeyQuery {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return query
	}
	predicates := []predicate.APIKey{
		entapikey.NameContainsFold(keyword),
		entapikey.KeyHintContainsFold(keyword),
	}
	if id, err := strconv.Atoi(keyword); err == nil && id > 0 {
		predicates = append(predicates, entapikey.IDEQ(id))
	}
	if searchScope != appapikey.SearchScopeAPIKey {
		predicates = append(predicates, entapikey.HasUserWith(entuser.EmailContainsFold(keyword)))
	}
	return query.Where(entapikey.Or(predicates...))
}

// KeyUsage 查询 API Key 今日与近 30 天账面用量。
func (s *APIKeyStore) KeyUsage(ctx context.Context, keyIDs []int, todayStart time.Time) (map[int]appapikey.UsageCosts, error) {
	return queryAPIKeyUsage(ctx, s.db, keyIDs, todayStart)
}

// GetGroupAccess 校验用户对分组的访问权限。
func (s *APIKeyStore) GetGroupAccess(ctx context.Context, userID, groupID int) (appapikey.GroupAccess, error) {
	exists, err := s.db.Group.Query().
		Where(entgroup.IDEQ(groupID)).
		Exist(ctx)
	if err != nil {
		return appapikey.GroupAccess{}, err
	}
	if !exists {
		return appapikey.GroupAccess{Exists: false}, nil
	}

	allowed, err := s.db.Group.Query().
		Where(
			entgroup.IDEQ(groupID),
			entgroup.Or(
				entgroup.IsExclusiveEQ(false),
				entgroup.And(
					entgroup.IsExclusiveEQ(true),
					entgroup.HasAllowedUsersWith(entuser.IDEQ(userID)),
				),
			),
		).
		Exist(ctx)
	if err != nil {
		return appapikey.GroupAccess{}, err
	}
	return appapikey.GroupAccess{Exists: true, Allowed: allowed}, nil
}

// APIKeyHashExists 检查自定义密钥 hash 是否已被其他记录使用。
func (s *APIKeyStore) APIKeyHashExists(ctx context.Context, hash string, excludeID int) (bool, error) {
	query := s.db.APIKey.Query().Where(entapikey.KeyHashEQ(hash))
	if excludeID > 0 {
		query.Where(entapikey.IDNEQ(excludeID))
	}
	return query.Exist(ctx)
}

// Create 创建 API Key。
func (s *APIKeyStore) Create(ctx context.Context, mutation appapikey.Mutation) (appapikey.Key, error) {
	builder := s.db.APIKey.Create()
	applyAPIKeyMutationCreate(builder, mutation)

	item, err := builder.Save(ctx)
	if err != nil {
		return appapikey.Key{}, err
	}
	return s.loadByID(ctx, item.ID)
}

// UpdateOwned 更新当前用户的 API Key。
func (s *APIKeyStore) UpdateOwned(ctx context.Context, userID, id int, mutation appapikey.Mutation) (appapikey.Key, error) {
	return s.updateByID(ctx, id, mutation, &userID)
}

// UpdateAdmin 管理员更新 API Key。
func (s *APIKeyStore) UpdateAdmin(ctx context.Context, id int, mutation appapikey.Mutation) (appapikey.Key, error) {
	return s.updateByID(ctx, id, mutation, nil)
}

// ResetUsageAdmin 管理员重置 API Key 累计用量。
func (s *APIKeyStore) ResetUsageAdmin(ctx context.Context, id int) (appapikey.Key, error) {
	if err := s.db.APIKey.UpdateOneID(id).
		Where(entapikey.DeletedAtIsNil()).
		SetUsedQuota(0).
		SetUsedQuotaActual(0).
		SetBalanceAlertNotified(false).
		Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return appapikey.Key{}, appapikey.ErrKeyNotFound
		}
		return appapikey.Key{}, err
	}
	return s.loadByID(ctx, id)
}

// DeleteOwned 删除当前用户 API Key。
func (s *APIKeyStore) DeleteOwned(ctx context.Context, userID, id int) (appapikey.Key, error) {
	item, err := s.findOwnedAPIKeyWithEdges(ctx, userID, id)
	if err != nil {
		return appapikey.Key{}, err
	}
	// Keep the owner, ID, usage edges and counters for already admitted requests.
	// Retire both secrets and release the custom key hash in the same update.
	err = s.db.APIKey.UpdateOneID(id).
		Where(entapikey.DeletedAtIsNil(), entapikey.HasUserWith(entuser.IDEQ(userID)), entapikey.KeyHashEQ(item.KeyHash)).
		SetDeletedAt(time.Now()).SetStatus(entapikey.StatusDisabled).
		SetKeyHash("deleted:" + strconv.Itoa(id)).ClearKeyEncrypted().
		SetBalanceAlertEnabled(false).SetBalanceAlertEmail("").Exec(ctx)
	if ent.IsNotFound(err) {
		return appapikey.Key{}, appapikey.ErrKeyNotFound
	}
	if err != nil {
		return appapikey.Key{}, err
	}
	return mapAPIKey(item), nil
}

// FindOwned 查询当前用户的 API Key。
func (s *APIKeyStore) FindOwned(ctx context.Context, userID, id int) (appapikey.Key, error) {
	item, err := s.findOwnedAPIKeyWithEdges(ctx, userID, id)
	if err != nil {
		return appapikey.Key{}, err
	}
	return mapAPIKey(item), nil
}

func (s *APIKeyStore) findOwnedAPIKeyWithEdges(ctx context.Context, userID, id int) (*ent.APIKey, error) {
	item, err := s.db.APIKey.Query().
		Where(entapikey.IDEQ(id), entapikey.DeletedAtIsNil(), entapikey.HasUserWith(entuser.IDEQ(userID))).
		WithUser().
		WithGroup().
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, appapikey.ErrKeyNotFound
		}
		return nil, err
	}
	return item, nil
}

func (s *APIKeyStore) updateByID(ctx context.Context, id int, mutation appapikey.Mutation, ownerUserID *int) (appapikey.Key, error) {
	needCurrent := shouldCheckBalanceAlertReset(mutation)
	current, err := s.apiKeyForUpdate(ctx, id, ownerUserID, needCurrent)
	if err != nil {
		return appapikey.Key{}, err
	}
	if current != nil && needCurrent {
		mutation.ResetBalanceAlertNotified = shouldResetBalanceAlertNotified(current, mutation)
	}
	builder := s.db.APIKey.UpdateOneID(id).Where(entapikey.DeletedAtIsNil())
	if ownerUserID != nil {
		builder.Where(entapikey.HasUserWith(entuser.IDEQ(*ownerUserID)))
	}
	applyAPIKeyMutationUpdate(builder, mutation)
	if err := builder.Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return appapikey.Key{}, appapikey.ErrKeyNotFound
		}
		return appapikey.Key{}, err
	}
	return s.loadByID(ctx, id)
}

func (s *APIKeyStore) apiKeyForUpdate(ctx context.Context, id int, ownerUserID *int, needCurrent bool) (*ent.APIKey, error) {
	if ownerUserID == nil && !needCurrent {
		return nil, nil
	}
	query := s.db.APIKey.Query().Where(entapikey.IDEQ(id), entapikey.DeletedAtIsNil())
	if ownerUserID != nil {
		query.Where(entapikey.HasUserWith(entuser.IDEQ(*ownerUserID)))
	}
	item, err := query.Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, appapikey.ErrKeyNotFound
		}
		return nil, err
	}
	return item, nil
}

func shouldCheckBalanceAlertReset(mutation appapikey.Mutation) bool {
	return mutation.QuotaUSD != nil ||
		mutation.BalanceAlertEnabled != nil ||
		mutation.BalanceAlertEmail != nil ||
		mutation.BalanceAlertThreshold != nil
}

func shouldResetBalanceAlertNotified(current *ent.APIKey, mutation appapikey.Mutation) bool {
	if mutation.QuotaUSD != nil && *mutation.QuotaUSD > current.QuotaUsd {
		return true
	}

	enabled := current.BalanceAlertEnabled
	if mutation.BalanceAlertEnabled != nil {
		enabled = *mutation.BalanceAlertEnabled
	}
	email := strings.TrimSpace(current.BalanceAlertEmail)
	if mutation.BalanceAlertEmail != nil {
		email = strings.TrimSpace(*mutation.BalanceAlertEmail)
	}
	threshold := current.BalanceAlertThreshold
	if mutation.BalanceAlertThreshold != nil {
		threshold = *mutation.BalanceAlertThreshold
	}
	if !enabled || email == "" || threshold <= 0 {
		return false
	}

	return balanceAlertConfigChanged(current, mutation)
}

func balanceAlertConfigChanged(current *ent.APIKey, mutation appapikey.Mutation) bool {
	if mutation.BalanceAlertEnabled != nil && *mutation.BalanceAlertEnabled != current.BalanceAlertEnabled {
		return true
	}
	if mutation.BalanceAlertEmail != nil && strings.TrimSpace(*mutation.BalanceAlertEmail) != strings.TrimSpace(current.BalanceAlertEmail) {
		return true
	}
	if mutation.BalanceAlertThreshold != nil && *mutation.BalanceAlertThreshold != current.BalanceAlertThreshold {
		return true
	}
	return false
}

func (s *APIKeyStore) loadByID(ctx context.Context, id int) (appapikey.Key, error) {
	item, err := s.db.APIKey.Query().
		Where(entapikey.IDEQ(id), entapikey.DeletedAtIsNil()).
		WithUser().
		WithGroup().
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return appapikey.Key{}, appapikey.ErrKeyNotFound
		}
		return appapikey.Key{}, err
	}
	return mapAPIKey(item), nil
}

func applyAPIKeyMutationCreate(builder *ent.APIKeyCreate, mutation appapikey.Mutation) {
	if mutation.Name != nil {
		builder.SetName(*mutation.Name)
	}
	if mutation.KeyHint != nil {
		builder.SetKeyHint(*mutation.KeyHint)
	}
	if mutation.KeyHash != nil {
		builder.SetKeyHash(*mutation.KeyHash)
	}
	if mutation.KeyEncrypted != nil {
		builder.SetKeyEncrypted(*mutation.KeyEncrypted)
	}
	if mutation.UserID != nil {
		builder.SetUserID(*mutation.UserID)
	}
	if mutation.GroupID != nil {
		builder.SetGroupID(*mutation.GroupID)
	}
	if mutation.HasIPWhitelist {
		builder.SetIPWhitelist(cloneStringSlice(mutation.IPWhitelist))
	}
	if mutation.HasIPBlacklist {
		builder.SetIPBlacklist(cloneStringSlice(mutation.IPBlacklist))
	}
	if mutation.QuotaUSD != nil {
		builder.SetQuotaUsd(*mutation.QuotaUSD)
	}
	if mutation.SellRate != nil {
		builder.SetSellRate(*mutation.SellRate)
	}
	if mutation.MaxConcurrency != nil {
		builder.SetMaxConcurrency(*mutation.MaxConcurrency)
	}
	if mutation.MaxRPM != nil {
		builder.SetMaxRpm(*mutation.MaxRPM)
	}
	if mutation.MaxNonResponsesRPM != nil {
		builder.SetMaxNonResponsesRpm(*mutation.MaxNonResponsesRPM)
	}
	if mutation.BalanceAlertEnabled != nil {
		builder.SetBalanceAlertEnabled(*mutation.BalanceAlertEnabled)
	}
	if mutation.BalanceAlertEmail != nil {
		builder.SetBalanceAlertEmail(*mutation.BalanceAlertEmail)
	}
	if mutation.BalanceAlertThreshold != nil {
		builder.SetBalanceAlertThreshold(*mutation.BalanceAlertThreshold)
	}
	if mutation.HasExpiresAt && mutation.ExpiresAt != nil {
		builder.SetExpiresAt(*mutation.ExpiresAt)
	}
	if mutation.Status != nil {
		builder.SetStatus(entapikey.Status(*mutation.Status))
	}
}

func applyAPIKeyMutationUpdate(builder *ent.APIKeyUpdateOne, mutation appapikey.Mutation) {
	if mutation.KeyHint != nil {
		builder.SetKeyHint(*mutation.KeyHint)
	}
	if mutation.KeyHash != nil {
		builder.SetKeyHash(*mutation.KeyHash)
	}
	if mutation.KeyEncrypted != nil {
		builder.SetKeyEncrypted(*mutation.KeyEncrypted)
	}
	if mutation.Name != nil {
		builder.SetName(*mutation.Name)
	}
	if mutation.GroupID != nil {
		builder.SetGroupID(*mutation.GroupID)
	}
	if mutation.HasIPWhitelist {
		builder.SetIPWhitelist(cloneStringSlice(mutation.IPWhitelist))
	}
	if mutation.HasIPBlacklist {
		builder.SetIPBlacklist(cloneStringSlice(mutation.IPBlacklist))
	}
	if mutation.QuotaUSD != nil {
		builder.SetQuotaUsd(*mutation.QuotaUSD)
	}
	if mutation.SellRate != nil {
		builder.SetSellRate(*mutation.SellRate)
	}
	if mutation.MaxConcurrency != nil {
		builder.SetMaxConcurrency(*mutation.MaxConcurrency)
	}
	if mutation.MaxRPM != nil {
		builder.SetMaxRpm(*mutation.MaxRPM)
	}
	if mutation.MaxNonResponsesRPM != nil {
		builder.SetMaxNonResponsesRpm(*mutation.MaxNonResponsesRPM)
	}
	if mutation.BalanceAlertEnabled != nil {
		builder.SetBalanceAlertEnabled(*mutation.BalanceAlertEnabled)
	}
	if mutation.BalanceAlertEmail != nil {
		builder.SetBalanceAlertEmail(*mutation.BalanceAlertEmail)
	}
	if mutation.BalanceAlertThreshold != nil {
		builder.SetBalanceAlertThreshold(*mutation.BalanceAlertThreshold)
	}
	if mutation.ResetBalanceAlertNotified {
		builder.SetBalanceAlertNotified(false)
	}
	if mutation.HasExpiresAt {
		if mutation.ExpiresAt != nil {
			builder.SetExpiresAt(*mutation.ExpiresAt)
		} else {
			builder.ClearExpiresAt()
		}
	}
	if mutation.Status != nil {
		builder.SetStatus(entapikey.Status(*mutation.Status))
	}
}

func mapAPIKey(item *ent.APIKey) appapikey.Key {
	result := appapikey.Key{
		ID:                    item.ID,
		Name:                  item.Name,
		KeyHint:               item.KeyHint,
		KeyHash:               item.KeyHash,
		KeyEncrypted:          item.KeyEncrypted,
		IPWhitelist:           cloneStringSlice(item.IPWhitelist),
		IPBlacklist:           cloneStringSlice(item.IPBlacklist),
		QuotaUSD:              item.QuotaUsd,
		UsedQuota:             item.UsedQuota,
		UsedQuotaActual:       item.UsedQuotaActual,
		SellRate:              item.SellRate,
		MaxConcurrency:        item.MaxConcurrency,
		MaxRPM:                item.MaxRpm,
		MaxNonResponsesRPM:    item.MaxNonResponsesRpm,
		BalanceAlertEnabled:   item.BalanceAlertEnabled,
		BalanceAlertEmail:     item.BalanceAlertEmail,
		BalanceAlertThreshold: item.BalanceAlertThreshold,
		BalanceAlertNotified:  item.BalanceAlertNotified,
		Status:                item.Status.String(),
		CreatedAt:             item.CreatedAt,
		UpdatedAt:             item.UpdatedAt,
	}
	if item.ExpiresAt != nil {
		value := *item.ExpiresAt
		result.ExpiresAt = &value
	}
	if item.Edges.User != nil {
		result.UserID = item.Edges.User.ID
		result.UserEmail = item.Edges.User.Email
		result.Username = item.Edges.User.Username
	}
	if item.Edges.Group != nil {
		groupID := item.Edges.Group.ID
		result.GroupID = &groupID
		var userGroupRates map[int64]float64
		if item.Edges.User != nil {
			userGroupRates = item.Edges.User.GroupRates
		}
		result.GroupRate = billing.ResolveBillingRateForGroup(userGroupRates, item.Edges.Group.ID, item.Edges.Group.RateMultiplier)
	}
	return result
}

func cloneStringSlice(input []string) []string {
	if input == nil {
		return nil
	}
	return append([]string(nil), input...)
}

var _ appapikey.Repository = (*APIKeyStore)(nil)
