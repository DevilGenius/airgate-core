package store

import (
	"context"
	"errors"
	"fmt"
	rand "math/rand/v2"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"

	"github.com/DevilGenius/airgate-core/ent"
	entaccount "github.com/DevilGenius/airgate-core/ent/account"
	entgroup "github.com/DevilGenius/airgate-core/ent/group"
	"github.com/DevilGenius/airgate-core/ent/predicate"
	entproxy "github.com/DevilGenius/airgate-core/ent/proxy"
	entusagelog "github.com/DevilGenius/airgate-core/ent/usagelog"
	"github.com/DevilGenius/airgate-core/internal/accountcredentials"
	"github.com/DevilGenius/airgate-core/internal/accountidentity"
	"github.com/DevilGenius/airgate-core/internal/accountscope"
	"github.com/DevilGenius/airgate-core/internal/accountusage"
	appaccount "github.com/DevilGenius/airgate-core/internal/app/account"
	appproxy "github.com/DevilGenius/airgate-core/internal/app/proxy"
	"github.com/DevilGenius/airgate-core/internal/modelpolicy"
	"github.com/DevilGenius/airgate-core/internal/pkg/usagemodel"
	"github.com/DevilGenius/airgate-core/internal/plantype"
	"github.com/DevilGenius/airgate-core/internal/reporting"
)

// AccountStore 使用 Ent 实现账号仓储。
type AccountStore struct {
	db                 *ent.Client
	accountCostBetween func(context.Context, *ent.Client, int, time.Time, time.Time) (float64, error)
}

// NewAccountStore 创建账号仓储。
func NewAccountStore(db *ent.Client) *AccountStore {
	return &AccountStore{db: db, accountCostBetween: queryAccountCostBetween}
}

func accountKeywordMatches(keyword string) predicate.Account {
	return entaccount.Or(
		entaccount.NameContains(keyword),
		entaccount.EmailContainsFold(keyword),
	)
}

func applyAccountListFilters(query *ent.AccountQuery, filter appaccount.ListFilter) *ent.AccountQuery {
	if filter.Keyword != "" {
		query = query.Where(accountKeywordMatches(filter.Keyword))
	}
	if platforms := splitCommaSeparated(filter.Platform); len(platforms) > 0 {
		query = query.Where(entaccount.PlatformIn(platforms...))
	}
	if filter.State != "" {
		query = query.Where(entaccount.StateEQ(entaccount.State(filter.State)))
	}
	// 认证类型独立取交集，避免 OAuth 选项绕过账号计划筛选。
	if types := splitCommaSeparated(filter.AuthType); len(types) > 0 {
		query = query.Where(entaccount.TypeIn(types...))
	}
	// 账号类型与 credentials 筛选共同构成 OR 并集：
	// 选中多个类型 / OAuth 套餐时任一匹配即可。
	typePredicates := make([]predicate.Account, 0, 1+len(filter.Credentials))
	if types := splitCommaSeparated(filter.AccountType); len(types) > 0 {
		typePredicates = append(typePredicates, entaccount.TypeIn(types...))
	}
	for _, credential := range filter.Credentials {
		typePredicates = append(typePredicates, accountCredentialStringMatches(credential))
	}
	if len(typePredicates) == 1 {
		query = query.Where(typePredicates[0])
	} else if len(typePredicates) > 1 {
		query = query.Where(entaccount.Or(typePredicates...))
	}
	// 分组并集：属于任一选中分组，或与"未分组"组合时取 OR。
	groupPredicates := make([]predicate.Account, 0, 2)
	if len(filter.GroupIDs) > 0 {
		groupPredicates = append(groupPredicates, entaccount.HasGroupsWith(entgroup.IDIn(filter.GroupIDs...)))
	}
	if filter.Ungrouped {
		groupPredicates = append(groupPredicates, entaccount.Not(entaccount.HasGroups()))
	}
	if len(groupPredicates) == 1 {
		query = query.Where(groupPredicates[0])
	} else if len(groupPredicates) > 1 {
		query = query.Where(entaccount.Or(groupPredicates...))
	}
	if len(filter.ProxyIDs) > 0 {
		query = query.Where(entaccount.HasProxyWith(entproxy.IDIn(filter.ProxyIDs...)))
	}
	if len(filter.IDs) > 0 {
		query = query.Where(entaccount.IDIn(filter.IDs...))
	}
	return query
}

// splitCommaSeparated 拆分逗号分隔的筛选值（去空白、去空项）。
func splitCommaSeparated(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.TrimSpace(part); value != "" {
			values = append(values, value)
		}
	}
	return values
}

func applyAccountListOrder(query *ent.AccountQuery, filter appaccount.ListFilter) *ent.AccountQuery {
	if !strings.EqualFold(strings.TrimSpace(filter.SortBy), "priority") {
		return query.Order(ent.Desc(entaccount.FieldCreatedAt))
	}
	order, direction := ent.Desc, " DESC"
	if strings.EqualFold(strings.TrimSpace(filter.SortDir), "asc") {
		order, direction = ent.Asc, " ASC"
	}
	if filter.SortGroupID <= 0 {
		return query.Order(order(entaccount.FieldPriority, entaccount.FieldCreatedAt, entaccount.FieldID))
	}
	return query.Unique(false).Order(func(selector *sql.Selector) {
		membership := sql.Table(entaccount.GroupsTable).As("priority_membership")
		override := sql.Table("routing_group_account_priorities").As("priority_override")
		selector.LeftJoin(membership).OnP(sql.And(
			sql.ColumnsEQ(membership.C("account_id"), selector.C(entaccount.FieldID)),
			sql.EQ(membership.C("group_id"), filter.SortGroupID),
		))
		selector.LeftJoin(override).OnP(sql.And(
			sql.ColumnsEQ(override.C("account_id"), membership.C("account_id")),
			sql.ColumnsEQ(override.C("group_id"), membership.C("group_id")),
		))
		selector.OrderExprFunc(func(expr *sql.Builder) {
			expr.WriteString("CASE WHEN ").Ident(membership.C("account_id")).WriteString(" IS NOT NULL THEN COALESCE(").
				Ident(override.C("priority")).WriteString(", ").Ident(selector.C(entaccount.FieldPriority)).
				WriteString(") END").WriteString(direction).WriteString(" NULLS LAST")
		})
	}, order(entaccount.FieldCreatedAt, entaccount.FieldID))
}

func accountCredentialStringMatches(filter appaccount.CredentialStringFilter) predicate.Account {
	if filter.Key == "" {
		return entaccount.IDEQ(-1)
	}

	predicates := make([]predicate.Account, 0, 3)
	if filter.Platform != "" {
		predicates = append(predicates, entaccount.PlatformEQ(filter.Platform))
	}
	if filter.AccountType != "" {
		predicates = append(predicates, entaccount.TypeEQ(filter.AccountType))
	}
	if filter.MatchMode == "unknown" {
		known := make([]predicate.Account, 0, len(filter.KnownPlans))
		for _, plan := range filter.KnownPlans {
			known = append(known, accountCredentialStringMatches(plan))
		}
		if len(known) > 0 {
			// SQL NOT alone cannot match missing/null JSON values.
			empty := accountCredentialStringMatches(appaccount.CredentialStringFilter{Key: filter.Key, MatchMode: "empty"})
			predicates = append(predicates, entaccount.Or(empty, entaccount.Not(entaccount.Or(known...))))
		}
		return entaccount.And(predicates...)
	}
	if filter.MatchMode == "empty" {
		predicates = append(predicates, func(s *sql.Selector) {
			s.Where(sql.Or(
				sql.Not(sqljson.HasKey(entaccount.FieldCredentials, sqljson.Path(filter.Key))),
				sqljson.ValueIsNull(entaccount.FieldCredentials, sqljson.Path(filter.Key)),
				sqljson.ValueEQ(entaccount.FieldCredentials, "", sqljson.Path(filter.Key)),
			))
		})
		return entaccount.And(predicates...)
	}

	values := nonEmptyStrings(filter.Values)
	if len(values) == 0 {
		return entaccount.IDEQ(-1)
	}
	predicates = append(predicates, func(s *sql.Selector) {
		valuePredicates := make([]*sql.Predicate, 0, len(values))
		for _, value := range values {
			switch filter.MatchMode {
			case "contains":
				valuePredicates = append(valuePredicates, jsonTextContains(entaccount.FieldCredentials, filter.Key, value))
			case "normalized_contains":
				if normalized := plantype.Compact(value); normalized != "" {
					valuePredicates = append(valuePredicates, normalizedJSONTextContains(entaccount.FieldCredentials, filter.Key, normalized))
				}
			default:
				valuePredicates = append(valuePredicates, sqljson.ValueEQ(entaccount.FieldCredentials, value, sqljson.Path(filter.Key)))
			}
		}
		if len(valuePredicates) == 0 {
			s.Where(sql.False())
			return
		}
		s.Where(sql.Or(valuePredicates...))
	})
	return entaccount.And(predicates...)
}

// Use literal, case-sensitive substring matching on both PostgreSQL and SQLite,
// matching plantype.Filter.MatchesValue (SQLite LIKE is case-insensitive).
func jsonTextContains(column, key, value string) *sql.Predicate {
	return sql.P(func(b *sql.Builder) {
		if b.Dialect() == dialect.Postgres {
			b.WriteString("STRPOS(")
		} else {
			b.WriteString("INSTR(")
		}
		b.WriteString("COALESCE(")
		b.Join(sqljson.ValuePath(column, sqljson.Path(key), sqljson.Unquote(true)))
		b.WriteString(", ''), ").Arg(value).WriteString(") > 0")
	})
}

func normalizedJSONTextContains(column, key, normalized string) *sql.Predicate {
	return sql.P(func(b *sql.Builder) {
		if b.Dialect() == dialect.Postgres {
			b.WriteString("REGEXP_REPLACE(LOWER(COALESCE(")
			b.Join(sqljson.ValuePath(column, sqljson.Path(key), sqljson.Unquote(true)))
			b.WriteString(", '')), '[^a-z0-9]+', '', 'g')")
		} else {
			b.WriteString("REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(REPLACE(LOWER(COALESCE(")
			b.Join(sqljson.ValuePath(column, sqljson.Path(key), sqljson.Unquote(true)))
			b.WriteString(", '')), '_', ''), '-', ''), ' ', ''), '.', ''), '/', ''), ':', '')")
		}
		b.WriteString(" LIKE ").Arg("%" + normalized + "%")
	})
}

func nonEmptyStrings(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			result = append(result, value)
		}
	}
	return result
}

// List 查询账号列表。
func (s *AccountStore) List(ctx context.Context, filter appaccount.ListFilter) ([]appaccount.Account, int64, error) {
	query := applyAccountListFilters(accountscope.Query(s.db), filter)

	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, err
	}

	accounts, err := applyAccountListOrder(query, filter).
		WithGroups().
		WithProxy().
		Offset((filter.Page - 1) * filter.PageSize).
		Limit(filter.PageSize).
		All(ctx)
	if err != nil {
		return nil, 0, err
	}

	return mapAccounts(accounts), int64(total), nil
}

// ListAll 查询符合筛选条件的全部账号（不分页，用于导出）。
func (s *AccountStore) ListAll(ctx context.Context, filter appaccount.ListFilter) ([]appaccount.Account, error) {
	query := applyAccountListFilters(accountscope.Query(s.db), filter)

	accounts, err := applyAccountListOrder(query, filter).
		WithGroups().
		WithProxy().
		All(ctx)
	if err != nil {
		return nil, err
	}

	return mapAccounts(accounts), nil
}

// ListFreeAccountMetadata 只读取 Free 汇总和 401 子集所需字段，不加载任何边或运行态字段。
func (s *AccountStore) ListFreeAccountMetadata(ctx context.Context, platform string) ([]appaccount.Account, error) {
	accounts, err := accountscope.Query(s.db).
		Where(entaccount.PlatformEQ(platform)).
		Select(
			entaccount.FieldID,
			entaccount.FieldName,
			entaccount.FieldEmail,
			entaccount.FieldPlatform,
			entaccount.FieldType,
			entaccount.FieldCredentials,
			entaccount.FieldState,
			entaccount.FieldErrorMsg,
		).
		All(ctx)
	if err != nil {
		return nil, err
	}

	result := make([]appaccount.Account, 0, len(accounts))
	for _, item := range accounts {
		account := appaccount.Account{
			ID:          item.ID,
			Name:        item.Name,
			Platform:    item.Platform,
			Type:        item.Type,
			Credentials: cloneCredentials(item.Credentials),
			State:       item.State.String(),
			ErrorMsg:    item.ErrorMsg,
		}
		if item.Email != nil {
			email := *item.Email
			account.Email = &email
		}
		result = append(result, account)
	}
	return result, nil
}

// OccupiedPriorities 返回现有未删除账号按优先级聚合后的占用数量。
// excludeIDs 用于批量更新：本次目标账号将在序列分配中重新定位，不能把旧位置算作占用。
func (s *AccountStore) OccupiedPriorities(ctx context.Context, excludeIDs []int) (map[int]int, error) {
	query := accountscope.Query(s.db)
	if len(excludeIDs) > 0 {
		query = query.Where(entaccount.IDNotIn(excludeIDs...))
	}
	return aggregateOccupiedPriorities(ctx, query)
}

// OccupiedEnabledPriorities 返回现有未删除且启用账号按优先级聚合后的占用数量。
// disabled 账号（包括 401/402 等凭证失效和手动关闭）不参与配置导入的序列分配。
func (s *AccountStore) OccupiedEnabledPriorities(ctx context.Context) (map[int]int, error) {
	query := accountscope.Query(s.db).Where(entaccount.StateNEQ(entaccount.StateDisabled))
	return aggregateOccupiedPriorities(ctx, query)
}

func aggregateOccupiedPriorities(ctx context.Context, query *ent.AccountQuery) (map[int]int, error) {
	var rows []struct {
		Priority int `json:"priority"`
		Count    int `json:"count"`
	}
	if err := query.GroupBy(entaccount.FieldPriority).Aggregate(ent.Count()).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	result := make(map[int]int, len(rows))
	for _, row := range rows {
		result[row.Priority] = row.Count
	}
	return result, nil
}

// allocateProxySlot assigns one stable username slot when an account is bound
// to a logical proxy group. The proxy row is locked on PostgreSQL so concurrent
// account creation cannot choose the same free slot.
type proxySlotAllocation struct {
	preferred *int
	requested *int
	random    bool
}

func allocateProxySlot(ctx context.Context, tx *ent.Tx, accountID, proxyID int, allocation proxySlotAllocation) (*int, error) {
	proxy, err := lockProxyForSlot(ctx, tx, proxyID)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, appproxy.ErrProxyNotFound
		}
		return nil, err
	}
	if proxy.Mode != entproxy.ModeGroup {
		if allocation.requested != nil || allocation.random {
			return nil, appproxy.ErrProxyAssignmentRequiresGroup
		}
		return nil, nil
	}
	if err := appproxy.ValidateConfig(proxy.Mode.String(), proxy.SlotStart, proxy.SlotEnd); err != nil {
		return nil, err
	}

	if allocation.requested != nil {
		if *allocation.requested < proxy.SlotStart || *allocation.requested > proxy.SlotEnd {
			return nil, appproxy.ErrInvalidProxySlotRange
		}
		slot := *allocation.requested
		return &slot, nil
	}
	if allocation.preferred != nil && *allocation.preferred >= proxy.SlotStart && *allocation.preferred <= proxy.SlotEnd {
		slot := *allocation.preferred
		return &slot, nil
	}
	if tx.Driver().Dialect() == dialect.Postgres {
		orderBy := "candidate.slot"
		if allocation.random {
			orderBy = "random()"
		}
		query := `
SELECT candidate.slot
FROM generate_series($1::integer, $2::integer) AS candidate(slot)
LEFT JOIN accounts AS bound_account
	ON bound_account.account_proxy = $3::integer
	AND bound_account.proxy_slot = candidate.slot
	AND bound_account.id <> $4::integer
WHERE bound_account.id IS NULL
ORDER BY ` + orderBy + `
LIMIT 1`
		var rows sql.Rows
		if err := tx.Driver().Query(ctx, query, []any{proxy.SlotStart, proxy.SlotEnd, proxyID, accountID}, &rows); err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		if rows.Next() {
			var slot int
			if err := rows.Scan(&slot); err != nil {
				return nil, err
			}
			return &slot, nil
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		slot := proxy.SlotStart + rand.IntN(proxy.SlotEnd-proxy.SlotStart+1)
		return &slot, nil
	}

	var occupiedRows []struct {
		Slot int `json:"proxy_slot"`
	}
	if err := tx.Account.Query().
		Where(
			entaccount.HasProxyWith(entproxy.IDEQ(proxyID)),
			entaccount.ProxySlotNotNil(),
			entaccount.IDNotIn(accountID),
		).
		Select(entaccount.FieldProxySlot).
		Scan(ctx, &occupiedRows); err != nil {
		return nil, err
	}
	occupied := make(map[int]struct{}, len(occupiedRows))
	for _, row := range occupiedRows {
		occupied[row.Slot] = struct{}{}
	}
	free := make([]int, 0, proxy.SlotEnd-proxy.SlotStart+1-len(occupied))
	for slot := proxy.SlotStart; slot <= proxy.SlotEnd; slot++ {
		if _, exists := occupied[slot]; exists {
			continue
		}
		if !allocation.random {
			return &slot, nil
		}
		free = append(free, slot)
	}
	if len(free) > 0 {
		slot := free[rand.IntN(len(free))]
		return &slot, nil
	}
	slot := proxy.SlotStart + rand.IntN(proxy.SlotEnd-proxy.SlotStart+1)
	return &slot, nil
}

func lockProxyForSlot(ctx context.Context, tx *ent.Tx, proxyID int) (*ent.Proxy, error) {
	if tx.Driver().Dialect() == dialect.Postgres {
		var rows sql.Rows
		if err := tx.Driver().Query(ctx,
			"SELECT id FROM proxies WHERE id = $1 FOR UPDATE",
			[]any{proxyID}, &rows); err != nil {
			return nil, err
		}
		found := rows.Next()
		if found {
			var id int
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, err
			}
		}
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil {
			return nil, rowsErr
		}
		if !found {
			return tx.Proxy.Get(ctx, proxyID)
		}
	}
	return tx.Proxy.Get(ctx, proxyID)
}

// Create 创建账号；同邮箱软删除账号会复用原行并恢复，同平台 OAuth 账号会刷新凭证。
func (s *AccountStore) Create(ctx context.Context, input appaccount.CreateInput) (appaccount.Account, error) {
	if input.AutoName {
		input = appaccount.NormalizeCreateNaming(input)
	}
	resolvedEmail, resolvedCredentials, identityErr := accountidentity.Resolve(input.Email, input.Credentials)
	if identityErr != nil {
		return appaccount.Account{}, mapAccountIdentityError(identityErr)
	}
	input.Email = resolvedEmail
	input.Credentials = resolvedCredentials

	rateMultiplier := accountRateMultiplierOrDefault(input.RateMultiplier)
	tx, err := s.db.Tx(ctx)
	if err != nil {
		return appaccount.Account{}, err
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if input.ProxyID != nil {
		if _, proxyErr := tx.Proxy.Get(ctx, int(*input.ProxyID)); proxyErr != nil {
			if ent.IsNotFound(proxyErr) {
				return appaccount.Account{}, appproxy.ErrProxyNotFound
			}
			return appaccount.Account{}, proxyErr
		}
	}

	accountID := 0
	proxyBindingRequested := false
	if input.Email != nil {
		existing, queryErr := tx.Account.Query().
			Where(entaccount.EmailEQ(*input.Email)).
			Only(ctx)
		switch {
		case queryErr == nil:
			if existing.DeletedAt == nil {
				if !sameOAuthAccount(existing, input) {
					return appaccount.Account{}, appaccount.ErrAccountEmailExists
				}
				item, saveErr := tx.Account.UpdateOneID(existing.ID).
					Where(entaccount.DeletedAtIsNil()).
					SetCredentials(cloneCredentials(input.Credentials)).
					SetState(entaccount.StateActive).
					ClearStateUntil().
					SetErrorMsg("").
					Save(ctx)
				if saveErr != nil {
					if ent.IsNotFound(saveErr) {
						return appaccount.Account{}, appaccount.ErrAccountEmailExists
					}
					return appaccount.Account{}, mapAccountEmailConstraint(saveErr)
				}
				accountID = item.ID
				break
			}
			// Restoring an existing row reuses its name, regardless of the new
			// plan or credential type. Only a genuinely new account consumes an index.
			if input.AutoName {
				input.Name = existing.Name
				input.AutoName = false
			}
			input.Name, err = allocateAccountName(ctx, tx, input)
			if err != nil {
				return appaccount.Account{}, err
			}
			builder := tx.Account.UpdateOneID(existing.ID).
				Where(entaccount.DeletedAtNotNil()).
				SetName(input.Name).
				SetEmail(*input.Email).
				SetPlatform(input.Platform).
				SetType(input.Type).
				SetCredentials(cloneCredentials(input.Credentials)).
				SetModelPolicy(cloneModelPolicy(input.ModelPolicy)).
				SetState(entaccount.StateActive).
				ClearStateUntil().
				SetPriority(input.Priority).
				SetMaxConcurrency(input.MaxConcurrency).
				SetRateMultiplier(rateMultiplier).
				SetModelDowngradeThreshold(input.ModelDowngradeThreshold).
				SetNillableSchedulingWeight(input.SchedulingWeight).
				SetErrorMsg("").
				SetUpstreamIsPool(input.UpstreamIsPool).
				ClearDeletedAt().
				ClearGroups().
				ClearProxy().
				ClearProxySlot()
			if input.Extra == nil {
				builder = builder.SetExtra(map[string]interface{}{})
			} else {
				builder = builder.SetExtra(input.Extra)
			}
			if len(input.GroupIDs) > 0 {
				builder = builder.AddGroupIDs(toIntSlice(input.GroupIDs)...)
			}
			if input.ProxyID != nil {
				builder = builder.SetProxyID(int(*input.ProxyID))
			}
			item, saveErr := builder.Save(ctx)
			if saveErr != nil {
				if ent.IsNotFound(saveErr) {
					return appaccount.Account{}, appaccount.ErrAccountEmailExists
				}
				return appaccount.Account{}, mapAccountEmailConstraint(saveErr)
			}
			accountID = item.ID
			proxyBindingRequested = true
		case ent.IsNotFound(queryErr):
			// 继续创建新账号。
		default:
			return appaccount.Account{}, queryErr
		}
	}

	if accountID == 0 {
		input.Name, err = allocateAccountName(ctx, tx, input)
		if err != nil {
			return appaccount.Account{}, err
		}
		builder := tx.Account.Create().
			SetName(input.Name).
			SetNillableEmail(input.Email).
			SetPlatform(input.Platform).
			SetType(input.Type).
			SetCredentials(cloneCredentials(input.Credentials)).
			SetModelPolicy(cloneModelPolicy(input.ModelPolicy)).
			SetPriority(input.Priority).
			SetMaxConcurrency(input.MaxConcurrency).
			SetRateMultiplier(rateMultiplier).
			SetModelDowngradeThreshold(input.ModelDowngradeThreshold).
			SetNillableSchedulingWeight(input.SchedulingWeight).
			SetUpstreamIsPool(input.UpstreamIsPool)

		if input.Extra != nil {
			builder = builder.SetExtra(input.Extra)
		}
		if len(input.GroupIDs) > 0 {
			builder = builder.AddGroupIDs(toIntSlice(input.GroupIDs)...)
		}
		if input.ProxyID != nil {
			builder = builder.SetProxyID(int(*input.ProxyID))
		}

		item, saveErr := builder.Save(ctx)
		if saveErr != nil {
			return appaccount.Account{}, mapAccountEmailConstraint(saveErr)
		}
		accountID = item.ID
		proxyBindingRequested = true
	}

	if proxyBindingRequested {
		var slot *int
		if input.ProxyID != nil {
			allocation := proxySlotAllocation{}
			switch input.ProxyAssignment {
			case appproxy.AssignmentRandom:
				allocation.random = true
			case appproxy.AssignmentCustom:
				allocation.requested = input.ProxySlot
			}
			slot, err = allocateProxySlot(ctx, tx, accountID, int(*input.ProxyID), allocation)
			if err != nil {
				return appaccount.Account{}, err
			}
		}
		bindingUpdate := tx.Account.UpdateOneID(accountID)
		if slot == nil {
			bindingUpdate.ClearProxySlot()
		} else {
			bindingUpdate.SetProxySlot(*slot)
		}
		if err := bindingUpdate.Exec(ctx); err != nil {
			return appaccount.Account{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return appaccount.Account{}, err
	}
	return s.FindByID(ctx, accountID, appaccount.LoadOptions{WithGroups: true, WithProxy: true})
}

func sameOAuthAccount(existing *ent.Account, input appaccount.CreateInput) bool {
	return strings.EqualFold(strings.TrimSpace(existing.Platform), strings.TrimSpace(input.Platform)) &&
		strings.EqualFold(strings.TrimSpace(existing.Type), "oauth") &&
		strings.EqualFold(strings.TrimSpace(input.Type), "oauth")
}

// Update 更新账号。
func (s *AccountStore) Update(ctx context.Context, id int, input appaccount.UpdateInput) (appaccount.Account, error) {
	if input.ClearCognitionTest {
		query := `UPDATE accounts SET extra = json_remove(COALESCE(extra, '{}'), '$.cognition_degraded'), updated_at = ? WHERE id = ? AND deleted_at IS NULL`
		if s.db.Driver().Dialect() == dialect.Postgres {
			query = `UPDATE accounts SET extra = COALESCE(extra, '{}'::jsonb) - 'cognition_degraded', updated_at = $1 WHERE id = $2 AND deleted_at IS NULL`
		}
		var result sql.Result
		if err := s.db.Driver().Exec(ctx, query, []any{time.Now(), id}, &result); err != nil {
			return appaccount.Account{}, err
		}
		return s.FindByID(ctx, id, appaccount.LoadOptions{})
	}
	if input.CognitionDegraded != nil {
		value := "false"
		if *input.CognitionDegraded {
			value = "true"
		}
		query := `UPDATE accounts SET extra = json_set(COALESCE(extra, '{}'), '$.cognition_degraded', json(?)), updated_at = ? WHERE id = ? AND deleted_at IS NULL`
		if s.db.Driver().Dialect() == dialect.Postgres {
			query = `UPDATE accounts SET extra = jsonb_set(COALESCE(extra, '{}'::jsonb), '{cognition_degraded}', $1::jsonb, true), updated_at = $2 WHERE id = $3 AND deleted_at IS NULL`
		}
		var result sql.Result
		if err := s.db.Driver().Exec(ctx, query, []any{value, time.Now(), id}, &result); err != nil {
			return appaccount.Account{}, err
		}
		return s.FindByID(ctx, id, appaccount.LoadOptions{})
	}
	if input.AutomaticCredentials {
		updated, err := accountcredentials.UpdateAutomatic(ctx, s.db, id, input.Credentials)
		if err != nil {
			return appaccount.Account{}, err
		}
		return mapAccount(updated), nil
	}
	if input.HasEmail || input.Credentials != nil {
		var (
			resolvedEmail       *string
			resolvedCredentials map[string]string
			identityErr         error
		)
		if input.HasEmail && input.Credentials != nil {
			resolvedEmail, resolvedCredentials, identityErr = accountidentity.ResolveUpdate(
				nil,
				nil,
				input.Email,
				true,
				input.Credentials,
			)
		} else {
			current, queryErr := accountscope.QueryByID(s.db, id).
				Select(entaccount.FieldEmail, entaccount.FieldCredentials).
				Only(ctx)
			if queryErr != nil {
				if ent.IsNotFound(queryErr) {
					return appaccount.Account{}, appaccount.ErrAccountNotFound
				}
				return appaccount.Account{}, queryErr
			}
			resolvedEmail, resolvedCredentials, identityErr = accountidentity.ResolveUpdate(
				current.Email,
				current.Credentials,
				input.Email,
				input.HasEmail,
				input.Credentials,
			)
		}
		if identityErr != nil {
			return appaccount.Account{}, mapAccountIdentityError(identityErr)
		}
		input.Email = resolvedEmail
		input.HasEmail = true
		input.Credentials = resolvedCredentials
	}

	tx, err := s.db.Tx(ctx)
	if err != nil {
		return appaccount.Account{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if input.HasProxyID && input.ProxyID != nil {
		if _, proxyErr := tx.Proxy.Get(ctx, int(*input.ProxyID)); proxyErr != nil {
			if ent.IsNotFound(proxyErr) {
				return appaccount.Account{}, appproxy.ErrProxyNotFound
			}
			return appaccount.Account{}, proxyErr
		}
	}

	var current *ent.Account
	if input.HasProxyID || input.HasGroupIDs {
		query := accountscope.QueryByID(tx.Client(), id)
		if input.HasProxyID {
			query.WithProxy()
		}
		if input.HasGroupIDs {
			query.WithGroups(func(groups *ent.GroupQuery) { groups.Select(entgroup.FieldID) })
			if s.db.Driver().Dialect() == dialect.Postgres {
				query.Unique(false).Where(func(selector *sql.Selector) { selector.For(sql.LockNoKeyUpdate) })
			}
		}
		var queryErr error
		current, queryErr = query.Only(ctx)
		if queryErr != nil {
			if ent.IsNotFound(queryErr) {
				return appaccount.Account{}, appaccount.ErrAccountNotFound
			}
			return appaccount.Account{}, queryErr
		}
	}

	builder := accountscope.UpdateOneID(tx.Client(), id)

	if input.Name != nil {
		builder = builder.SetName(*input.Name)
	}
	if input.HasEmail {
		if input.Email == nil {
			builder = builder.ClearEmail()
		} else {
			builder = builder.SetEmail(*input.Email)
		}
	}
	if input.Type != nil {
		builder = builder.SetType(*input.Type)
	}
	if input.Credentials != nil {
		builder = builder.SetCredentials(cloneCredentials(input.Credentials))
	}
	if input.ModelPolicy != nil {
		builder = builder.SetModelPolicy(cloneModelPolicy(*input.ModelPolicy))
	}
	if input.State != nil {
		state := entaccount.State(*input.State)
		builder = builder.SetState(state)
		if state == entaccount.StateDisabled {
			builder = builder.ClearStateUntil()
		}
	}
	if input.ErrorMsg != nil {
		builder = builder.SetErrorMsg(*input.ErrorMsg)
	}
	if input.Priority != nil {
		builder = builder.SetPriority(*input.Priority)
	}
	if input.MaxConcurrency != nil {
		builder = builder.SetMaxConcurrency(*input.MaxConcurrency)
	}
	if input.RateMultiplier != nil {
		builder = builder.SetRateMultiplier(*input.RateMultiplier)
	}
	if input.SchedulingWeight != nil {
		builder = builder.SetSchedulingWeight(*input.SchedulingWeight)
	}
	if input.ModelDowngradeThreshold != nil {
		builder = builder.SetModelDowngradeThreshold(*input.ModelDowngradeThreshold)
	}
	if input.UpstreamIsPool != nil {
		builder = builder.SetUpstreamIsPool(*input.UpstreamIsPool)
	}
	if input.HasGroupIDs {
		requested := make(map[int]struct{}, len(input.GroupIDs))
		for _, groupID := range input.GroupIDs {
			requested[int(groupID)] = struct{}{}
		}
		for _, group := range current.Edges.Groups {
			if _, keep := requested[group.ID]; keep {
				delete(requested, group.ID)
			} else {
				builder.RemoveGroupIDs(group.ID)
			}
		}
		for groupID := range requested {
			builder.AddGroupIDs(groupID)
		}
	}
	if input.HasProxyID {
		if input.ProxyID == nil {
			builder = builder.ClearProxy().ClearProxySlot()
		} else {
			builder = builder.ClearProxy().SetProxyID(int(*input.ProxyID)).ClearProxySlot()
		}
	}
	if input.HasExtra {
		if input.Extra == nil {
			builder = builder.SetExtra(map[string]interface{}{})
		} else {
			builder = builder.SetExtra(input.Extra)
		}
	}

	if _, err := builder.Save(ctx); err != nil {
		if ent.IsNotFound(err) {
			return appaccount.Account{}, appaccount.ErrAccountNotFound
		}
		return appaccount.Account{}, mapAccountEmailConstraint(err)
	}
	if input.HasProxyID && input.ProxyID != nil {
		var currentProxyID *int
		if current.Edges.Proxy != nil {
			currentProxyID = &current.Edges.Proxy.ID
		}
		allocation := proxySlotAllocation{
			preferred: preferredSlotForProxy(currentProxyID, current.ProxySlot, int(*input.ProxyID)),
		}
		switch input.ProxyAssignment {
		case appproxy.AssignmentRandom:
			allocation.preferred = nil
			allocation.random = true
		case appproxy.AssignmentCustom:
			allocation.preferred = nil
			allocation.requested = input.ProxySlot
		}
		slot, err := allocateProxySlot(ctx, tx, id, int(*input.ProxyID), allocation)
		if err != nil {
			return appaccount.Account{}, err
		}
		bindingUpdate := tx.Account.UpdateOneID(id)
		if slot == nil {
			bindingUpdate.ClearProxySlot()
		} else {
			bindingUpdate.SetProxySlot(*slot)
		}
		if err := bindingUpdate.Exec(ctx); err != nil {
			return appaccount.Account{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return appaccount.Account{}, err
	}

	return s.FindByID(ctx, id, appaccount.LoadOptions{WithGroups: true, WithProxy: true})
}

func preferredSlotForProxy(currentProxyID, preferredSlot *int, targetProxyID int) *int {
	if currentProxyID == nil || *currentProxyID != targetProxyID {
		return nil
	}
	return preferredSlot
}

// Delete 软删除账号。保留凭证和关联边，供历史 Usage Log 回溯。
func (s *AccountStore) Delete(ctx context.Context, id int) error {
	if err := accountscope.UpdateOneID(s.db, id).
		SetDeletedAt(time.Now()).
		SetState(entaccount.StateDisabled).
		ClearProxySlot().
		ClearStateUntil().
		Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return appaccount.ErrAccountNotFound
		}
		return err
	}
	return nil
}

// FindByID 按 ID 查询账号。
func (s *AccountStore) FindByID(ctx context.Context, id int, opts appaccount.LoadOptions) (appaccount.Account, error) {
	query := accountscope.QueryByID(s.db, id)
	if opts.IncludeDeleted {
		query = s.db.Account.Query().Where(entaccount.IDEQ(id))
	}
	if opts.WithGroups {
		query = query.WithGroups()
	}
	if opts.WithProxy {
		query = query.WithProxy()
	}

	item, err := query.Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return appaccount.Account{}, appaccount.ErrAccountNotFound
		}
		return appaccount.Account{}, err
	}
	return mapAccount(item), nil
}

// ListByPlatform 按平台查询账号。
func (s *AccountStore) ListByPlatform(ctx context.Context, platform string) ([]appaccount.Account, error) {
	accounts, err := accountscope.Query(s.db).
		Where(entaccount.PlatformEQ(platform)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return mapAccounts(accounts), nil
}

// FindUsageLogs 查询账号在指定时间范围内的使用记录。
func (s *AccountStore) FindUsageLogs(ctx context.Context, id int, startDate, endDate time.Time) ([]appaccount.UsageLog, error) {
	if startDate.IsZero() || endDate.Before(startDate) || endDate.After(startDate.AddDate(0, 0, 366)) {
		return nil, appaccount.ErrInvalidDateRange
	}
	ctx, release, err := reporting.Acquire(ctx, fmt.Sprintf("account:%d", id))
	if err != nil {
		return nil, err
	}
	defer release()
	precision := time.Microsecond
	if s.db.Driver().Dialect() != dialect.Postgres {
		precision = time.Millisecond
	}
	// Preserve the inclusive endpoint at database/date-function precision.
	until := endDate.Truncate(precision).Add(precision)
	predicates := []predicate.UsageLog{
		entusagelog.HasAccountWith(entaccount.IDEQ(id)),
		usageTimeRange(s.db.Driver().Dialect(), startDate, until),
	}

	var logs []struct {
		CreatedAt    string  `json:"created_at"`
		Model        string  `json:"model"`
		Count        int     `json:"count"`
		InputTokens  int64   `json:"input_tokens"`
		OutputTokens int64   `json:"output_tokens"`
		TotalCost    float64 `json:"total_cost"`
		AccountCost  float64 `json:"account_cost"`
		ActualCost   float64 `json:"actual_cost"`
		DurationMs   int64   `json:"duration_ms"`
	}
	err = s.db.UsageLog.Query().
		Where(predicates...).
		Limit(reporting.MaxGroups+1).
		Aggregate(
			usageBucketTimestamp(s.db.Driver().Dialect(), "day", startDate, until, startDate.Location(), entusagelog.FieldModel),
			func(q *sql.Selector) string { return q.C(entusagelog.FieldModel) },
			ent.As(ent.Count(), "count"),
			ent.As(usageLogSum(entusagelog.FieldInputTokens), "input_tokens"),
			ent.As(usageLogSum(entusagelog.FieldOutputTokens), "output_tokens"),
			ent.As(usageLogSum(entusagelog.FieldTotalCost), "total_cost"),
			ent.As(usageLogSum(entusagelog.FieldAccountCost), "account_cost"),
			ent.As(usageLogSum(entusagelog.FieldActualCost), "actual_cost"),
			ent.As(usageLogSum(entusagelog.FieldDurationMs), "duration_ms"),
		).
		Scan(ctx, &logs)
	if err != nil {
		return nil, err
	}
	if len(logs) > reporting.MaxGroups {
		return nil, reporting.ErrTooManyGroups
	}

	result := make([]appaccount.UsageLog, 0, len(logs))
	for _, item := range logs {
		createdAt, err := time.Parse(time.RFC3339Nano, item.CreatedAt)
		if err != nil {
			return nil, err
		}
		result = append(result, appaccount.UsageLog{
			Count:        item.Count,
			Model:        item.Model,
			InputTokens:  int64(item.InputTokens),
			OutputTokens: int64(item.OutputTokens),
			TotalCost:    item.TotalCost,
			AccountCost:  item.AccountCost,
			ActualCost:   item.ActualCost,
			DurationMs:   item.DurationMs,
			CreatedAt:    createdAt,
		})
	}
	return result, nil
}

// BatchWindowStats 批量查询多个账号在 [startTime, now] 时间窗口内的聚合统计。
//
// 实现：一次 GROUP BY account_id 的聚合查询，覆盖所有传入的账号 ID。
// 返回的 map 只包含至少有一条 usage_log 的账号，其余账号由调用方按零值处理。
func (s *AccountStore) BatchWindowStats(ctx context.Context, accountIDs []int, startTime time.Time) (map[int]appaccount.AccountWindowStats, error) {
	if len(accountIDs) == 0 {
		return map[int]appaccount.AccountWindowStats{}, nil
	}

	var rows []struct {
		AccountID           int     `json:"account_usage_logs"`
		Count               int     `json:"count"`
		InputTokens         int64   `json:"input_tokens"`
		OutputTokens        int64   `json:"output_tokens"`
		CachedInputTokens   int64   `json:"cached_input_tokens"`
		CacheCreationTokens int64   `json:"cache_creation_tokens"`
		AccountCost         float64 `json:"account_cost"`
		ActualCost          float64 `json:"actual_cost"`
	}

	err := s.db.UsageLog.Query().
		Where(
			entusagelog.HasAccountWith(entaccount.IDIn(accountIDs...)),
			entusagelog.CreatedAtGTE(startTime),
		).
		GroupBy(entusagelog.AccountColumn).
		Aggregate(
			ent.Count(),
			ent.As(ent.Sum(entusagelog.FieldInputTokens), "input_tokens"),
			ent.As(ent.Sum(entusagelog.FieldOutputTokens), "output_tokens"),
			ent.As(ent.Sum(entusagelog.FieldCachedInputTokens), "cached_input_tokens"),
			ent.As(ent.Sum(entusagelog.FieldCacheCreationTokens), "cache_creation_tokens"),
			ent.As(ent.Sum(entusagelog.FieldAccountCost), "account_cost"),
			ent.As(ent.Sum(entusagelog.FieldActualCost), "actual_cost"),
		).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}

	result := make(map[int]appaccount.AccountWindowStats, len(rows))
	for _, r := range rows {
		if r.AccountID == 0 {
			continue
		}
		result[r.AccountID] = appaccount.AccountWindowStats{
			Requests:    int64(r.Count),
			Tokens:      r.InputTokens + r.OutputTokens + r.CachedInputTokens + r.CacheCreationTokens,
			AccountCost: r.AccountCost,
			UserCost:    r.ActualCost,
		}
	}
	return result, nil
}

// BatchImageStats 一次拿"今日生图数"和"累计生图数"两组聚合，
// 仅算 model 前缀 "gpt-image" 的请求。两条 GROUP BY 查询：
//
//	SELECT account_id, COUNT(*) FROM usage_log
//	  WHERE account_id IN (...) AND model LIKE 'gpt-image%' [AND created_at >= ?]
//	  GROUP BY account_id
//
// 调用方传 openai 平台的账号 ID 子集即可——chat-only 平台传进来不会出错（match 0 行），
// 只是浪费一次查询。
func (s *AccountStore) BatchImageStats(ctx context.Context, accountIDs []int, todayStart time.Time) (map[int]appaccount.AccountImageStats, error) {
	result := map[int]appaccount.AccountImageStats{}
	if len(accountIDs) == 0 {
		return result, nil
	}

	type row struct {
		AccountID int `json:"account_usage_logs"`
		Count     int `json:"count"`
	}

	// 累计：不带 created_at 限制
	var totalRows []row
	if err := s.db.UsageLog.Query().
		Where(
			entusagelog.HasAccountWith(entaccount.IDIn(accountIDs...)),
			entusagelog.ModelHasPrefix(usagemodel.ImagePrefix),
		).
		GroupBy(entusagelog.AccountColumn).
		Aggregate(ent.Count()).
		Scan(ctx, &totalRows); err != nil {
		return nil, err
	}
	for _, r := range totalRows {
		if r.AccountID == 0 {
			continue
		}
		entry := result[r.AccountID]
		entry.TotalCount = int64(r.Count)
		result[r.AccountID] = entry
	}

	// 今日：created_at >= todayStart
	var todayRows []row
	if err := s.db.UsageLog.Query().
		Where(
			entusagelog.HasAccountWith(entaccount.IDIn(accountIDs...)),
			entusagelog.ModelHasPrefix(usagemodel.ImagePrefix),
			entusagelog.CreatedAtGTE(todayStart),
		).
		GroupBy(entusagelog.AccountColumn).
		Aggregate(ent.Count()).
		Scan(ctx, &todayRows); err != nil {
		return nil, err
	}
	for _, r := range todayRows {
		if r.AccountID == 0 {
			continue
		}
		entry := result[r.AccountID]
		entry.TodayCount = int64(r.Count)
		result[r.AccountID] = entry
	}

	return result, nil
}

type preparedUsageGrowthWindow struct {
	observation accountusage.WindowObservation
	costDelta   float64
}

type preparedUsageGrowth struct {
	baseline accountusage.EstimateMeta
	fiveHour *preparedUsageGrowthWindow
	sevenDay *preparedUsageGrowthWindow
}

// ObserveUsageGrowth 累计基础 5h/7d 窗口当日已观测的用量增长。
// usage log 成本聚合在事务外完成；短事务只锁账号行、校验 meta 快照并写回。
// 若并发探测已更新 meta，则基于最新快照重新准备，避免覆盖其它进程的观测。
func (s *AccountStore) ObserveUsageGrowth(ctx context.Context, id int, observation appaccount.UsageGrowthObservation) error {
	if id <= 0 || observation.Day == "" || (observation.FiveHourPercent == nil && observation.SevenDayPercent == nil) {
		return nil
	}

	observedAt := observation.ObservedAt
	if observedAt.IsZero() {
		observedAt = time.Now()
	}
	for {
		prepared, err := s.prepareUsageGrowth(ctx, id, observation, observedAt)
		if err != nil {
			return err
		}
		retry, err := s.commitPreparedUsageGrowth(ctx, id, prepared)
		if err != nil {
			return err
		}
		if !retry {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

func (s *AccountStore) prepareUsageGrowth(
	ctx context.Context,
	accountID int,
	observation appaccount.UsageGrowthObservation,
	observedAt time.Time,
) (preparedUsageGrowth, error) {
	item, err := accountscope.QueryByID(s.db, accountID).
		Select(entaccount.FieldUsageEstimateMeta).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return preparedUsageGrowth{}, appaccount.ErrAccountNotFound
		}
		return preparedUsageGrowth{}, err
	}

	prepared := preparedUsageGrowth{baseline: accountusage.Clone(item.UsageEstimateMeta)}
	if observation.FiveHourPercent != nil {
		window := preparedUsageGrowthWindow{observation: accountusage.WindowObservation{
			Day:            observation.Day,
			ObservedAt:     observedAt,
			CurrentPercent: *observation.FiveHourPercent,
			MaxSampleGap:   accountusage.FiveHourMaxSampleGap,
		}}
		if err := s.prepareUsageGrowthWindow(ctx, accountID, prepared.baseline.FiveHour, &window); err != nil {
			return preparedUsageGrowth{}, err
		}
		prepared.fiveHour = &window
	}
	if observation.SevenDayPercent != nil {
		window := preparedUsageGrowthWindow{observation: accountusage.WindowObservation{
			Day:            observation.Day,
			ObservedAt:     observedAt,
			CurrentPercent: *observation.SevenDayPercent,
			MaxSampleGap:   accountusage.SevenDayMaxSampleGap,
		}}
		if err := s.prepareUsageGrowthWindow(ctx, accountID, prepared.baseline.SevenDay, &window); err != nil {
			return preparedUsageGrowth{}, err
		}
		prepared.sevenDay = &window
	}
	return prepared, nil
}

func (s *AccountStore) prepareUsageGrowthWindow(
	ctx context.Context,
	accountID int,
	baseline accountusage.WindowEstimate,
	prepared *preparedUsageGrowthWindow,
) error {
	interval, needsCost := baseline.CostInterval(prepared.observation)
	if !needsCost {
		return nil
	}
	query := s.accountCostBetween
	if query == nil {
		query = queryAccountCostBetween
	}
	costDelta, err := query(ctx, s.db, accountID, interval.Start, interval.End)
	if err != nil {
		return err
	}
	prepared.costDelta = costDelta
	return nil
}

// commitPreparedUsageGrowth 返回 retry=true 表示事务锁定后的 meta 已变化，调用方应重新准备成本区间。
func (s *AccountStore) commitPreparedUsageGrowth(
	ctx context.Context,
	id int,
	prepared preparedUsageGrowth,
) (retry bool, err error) {
	tx, err := s.db.Tx(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	client := tx.Client()
	query := accountscope.QueryByID(client, id)
	if s.db.Driver().Dialect() == dialect.Postgres {
		// Ent 当前未为 AccountQuery 生成 Modify；借助自定义 predicate 给 SELECT 加行锁，
		// 防止校验后到 JSONB 写回之间出现并发更新。
		query.Where(func(selector *sql.Selector) {
			selector.ForUpdate()
		})
	}
	item, err := query.Select(entaccount.FieldUsageEstimateMeta).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return false, appaccount.ErrAccountNotFound
		}
		return false, err
	}
	if !accountusage.Equal(item.UsageEstimateMeta, prepared.baseline) {
		return true, nil
	}

	meta := accountusage.Clone(item.UsageEstimateMeta)
	meta.Version = accountusage.EstimateMetaVersion
	changed := false
	if prepared.fiveHour != nil {
		changed = meta.ObserveWindows(true, prepared.fiveHour.observation.ObservedAt) || changed
	} else if prepared.sevenDay != nil {
		changed = meta.ObserveWindows(false, prepared.sevenDay.observation.ObservedAt) || changed
	}
	if prepared.fiveHour != nil {
		changed = meta.FiveHour.ApplyObservation(
			prepared.fiveHour.observation,
			prepared.fiveHour.costDelta,
		) || changed
	}
	if prepared.sevenDay != nil {
		changed = meta.SevenDay.ApplyObservation(
			prepared.sevenDay.observation,
			prepared.sevenDay.costDelta,
		) || changed
	}
	if !changed {
		return false, nil
	}
	if err := accountscope.UpdateOneID(client, id).SetUsageEstimateMeta(meta).Exec(ctx); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return false, nil
}

func queryAccountCostBetween(ctx context.Context, client *ent.Client, accountID int, start, end time.Time) (float64, error) {
	var rows []struct {
		Cost float64 `json:"cost"`
	}
	if err := client.UsageLog.Query().
		Where(
			entusagelog.HasAccountWith(entaccount.IDEQ(accountID)),
			entusagelog.CreatedAtGT(start),
			entusagelog.CreatedAtLTE(end),
		).
		Aggregate(ent.As(ent.Sum(entusagelog.FieldAccountCost), "cost")).
		Scan(ctx, &rows); err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	return rows[0].Cost, nil
}

func mapAccounts(accounts []*ent.Account) []appaccount.Account {
	result := make([]appaccount.Account, 0, len(accounts))
	for _, item := range accounts {
		result = append(result, mapAccount(item))
	}
	return result
}

func mapAccount(item *ent.Account) appaccount.Account {
	result := appaccount.Account{
		ID:                      item.ID,
		Name:                    item.Name,
		Platform:                item.Platform,
		Type:                    item.Type,
		Credentials:             cloneCredentials(item.Credentials),
		ModelPolicy:             cloneModelPolicy(item.ModelPolicy),
		State:                   item.State.String(),
		Priority:                item.Priority,
		MaxConcurrency:          item.MaxConcurrency,
		RateMultiplier:          item.RateMultiplier,
		ModelDowngradeThreshold: item.ModelDowngradeThreshold,
		SchedulingWeight:        item.SchedulingWeight,
		ErrorMsg:                item.ErrorMsg,
		UpstreamIsPool:          item.UpstreamIsPool,
		UsageEstimateMeta:       accountusage.Clone(item.UsageEstimateMeta),
		Extra:                   cloneAnyMap(item.Extra),
		CreatedAt:               item.CreatedAt,
		UpdatedAt:               item.UpdatedAt,
	}
	if item.ProxySlot != nil {
		value := *item.ProxySlot
		result.ProxySlot = &value
	}

	if item.Email != nil {
		value := *item.Email
		result.Email = &value
	}
	if item.LastUsedAt != nil {
		value := *item.LastUsedAt
		result.LastUsedAt = &value
	}
	if item.LastProbeAt != nil {
		value := *item.LastProbeAt
		result.LastProbeAt = &value
	}
	if item.DeletedAt != nil {
		value := *item.DeletedAt
		result.DeletedAt = &value
	}
	if item.StateUntil != nil {
		value := *item.StateUntil
		result.StateUntil = &value
	}
	if item.Edges.Proxy != nil {
		proxy := appproxy.Proxy{
			ID:        item.Edges.Proxy.ID,
			Mode:      item.Edges.Proxy.Mode.String(),
			Protocol:  string(item.Edges.Proxy.Protocol),
			Address:   item.Edges.Proxy.Address,
			Port:      item.Edges.Proxy.Port,
			Username:  item.Edges.Proxy.Username,
			Password:  item.Edges.Proxy.Password,
			SlotStart: item.Edges.Proxy.SlotStart,
			SlotEnd:   item.Edges.Proxy.SlotEnd,
		}
		if username, err := proxy.UsernameForSlot(item.ProxySlot); err == nil {
			proxy.Username = username
		}
		result.Proxy = &appaccount.Proxy{
			ID:        proxy.ID,
			Mode:      proxy.Mode,
			Protocol:  proxy.Protocol,
			Address:   proxy.Address,
			Port:      proxy.Port,
			Username:  proxy.Username,
			Password:  proxy.Password,
			SlotStart: proxy.SlotStart,
			SlotEnd:   proxy.SlotEnd,
		}
	}
	for _, relatedGroup := range item.Edges.Groups {
		result.GroupIDs = append(result.GroupIDs, int64(relatedGroup.ID))
	}

	return result
}

func mapAccountEmailConstraint(err error) error {
	if err == nil || !ent.IsConstraintError(err) {
		return err
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "account_email_key") || strings.Contains(message, "accounts.email") {
		return appaccount.ErrAccountEmailExists
	}
	return err
}

func mapAccountIdentityError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, accountidentity.ErrInvalidEmail):
		return appaccount.ErrInvalidAccountEmail
	case errors.Is(err, accountidentity.ErrEmailMismatch):
		return appaccount.ErrAccountEmailMismatch
	default:
		return err
	}
}

func toIntSlice(values []int64) []int {
	result := make([]int, 0, len(values))
	for _, value := range values {
		result = append(result, int(value))
	}
	return result
}

func accountRateMultiplierOrDefault(value *float64) float64 {
	if value == nil {
		return 1
	}
	return *value
}

func cloneCredentials(input map[string]string) map[string]string {
	if input == nil {
		return nil
	}
	cloned := make(map[string]string, len(input))
	for key, value := range input {
		cloned[key] = value
	}
	return cloned
}

func cloneModelPolicy(input modelpolicy.Policy) modelpolicy.Policy {
	return modelpolicy.Clone(input)
}

func cloneAnyMap(input map[string]interface{}) map[string]any {
	if input == nil {
		return nil
	}
	cloned := make(map[string]any, len(input))
	for key, value := range input {
		cloned[key] = value
	}
	return cloned
}

var _ appaccount.Repository = (*AccountStore)(nil)
