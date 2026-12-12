package routegraph

import (
	"context"
	"database/sql"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DevilGenius/airgate-core/ent"
	entapikey "github.com/DevilGenius/airgate-core/ent/apikey"
	entgroup "github.com/DevilGenius/airgate-core/ent/group"
	entuser "github.com/DevilGenius/airgate-core/ent/user"
	"github.com/DevilGenius/airgate-core/internal/accountscope"
	"github.com/DevilGenius/airgate-core/internal/dispatchresolver"
	"github.com/DevilGenius/airgate-core/internal/modelpolicy"
	"github.com/DevilGenius/airgate-core/internal/plantype"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

type Snapshot struct {
	groupsByID       map[int]*GroupNode
	groupsByPlatform map[string][]*GroupNode
	usersByID        map[int]*UserNode
	apiKeysByID      map[int]*APIKeyNode
	refreshedAt      time.Time
}

type GroupNode struct {
	ID                       int
	Name                     string
	Platform                 string
	RateMultiplier           float64
	IsExclusive              bool
	AllowedUsers             map[int]struct{}
	ModelRouting             map[string][]int64
	ModelPolicy              modelpolicy.Policy
	AccountTypeModelPolicies map[string]modelpolicy.Policy
	DispatchDSL              sdk.DispatchDSL
	DispatchResolver         *dispatchresolver.CompiledResolver
	OperationPolicies        map[string]bool
	PluginSettings           map[string]map[string]string
	ServiceTier              string
	SortWeight               int
	UpdatedAt                time.Time
	Accounts                 []*AccountNode

	accountRefs         []*ent.Account
	credentialByID      map[int]*AccountNode
	credentials         map[[2]string]*credentialPool
	modelPolicy         modelpolicy.Compiled
	accountTypePolicies []compiledAccountTypePolicy
	hasModelConstraints bool
}

type AccountNode struct {
	Account     *ent.Account
	ModelPolicy modelpolicy.Policy

	modelPolicy  modelpolicy.Compiled
	categoryKeys []string
}

// CredentialAccounts is the live authorization view for bundle routing. It
// deliberately excludes obsolete group model rules and platform restrictions;
// account-local restrictions and current membership still narrow access.
// Both the slice and its account objects belong to the immutable group snapshot.
func (g *GroupNode) CredentialAccounts(platform, accountType, model string) []*ent.Account {
	if g == nil {
		return nil
	}
	return g.credentials[[2]string{platform, accountType}].forModel(model)
}

func (g *GroupNode) CredentialAccount(id int, platform, accountType, model string) *ent.Account {
	if g == nil {
		return nil
	}
	node := g.credentialByID[id]
	if node == nil || node.Account.DeletedAt != nil || !node.modelPolicy.Allows(model) {
		return nil
	}
	a := node.Account
	if a.Platform != platform || a.Type != accountType {
		return nil
	}
	return a
}

type compiledAccountTypePolicy struct {
	key    string
	policy modelpolicy.Compiled
}

var knownAccountCategories = map[string]struct{}{
	plantype.Free:       {},
	plantype.Plus:       {},
	plantype.Pro:        {},
	plantype.Team:       {},
	plantype.Enterprise: {},
}

type UserNode struct {
	ID             int
	Email          string
	Status         entuser.Status
	Balance        float64
	GroupRates     map[int64]float64
	MaxConcurrency int
}

type APIKeyNode struct {
	ID        int
	UserID    int
	Status    entapikey.Status
	QuotaUSD  float64
	UsedQuota float64
	SellRate  float64
	ExpiresAt *time.Time
}

type APIKeyInactiveReason string

const (
	APIKeyInactiveNone      APIKeyInactiveReason = ""
	APIKeyInactiveMissing   APIKeyInactiveReason = "missing"
	APIKeyInactiveDisabled  APIKeyInactiveReason = "disabled"
	APIKeyInactiveExpired   APIKeyInactiveReason = "expired"
	APIKeyInactiveExhausted APIKeyInactiveReason = "quota_exhausted"
)

func (u *UserNode) Active() bool {
	return u != nil && u.Status == entuser.StatusActive
}

func (k *APIKeyNode) Active(now time.Time) bool {
	return k.InactiveReason(now) == APIKeyInactiveNone
}

func (k *APIKeyNode) InactiveReason(now time.Time) APIKeyInactiveReason {
	if k == nil {
		return APIKeyInactiveMissing
	}
	if k.Status != entapikey.StatusActive {
		return APIKeyInactiveDisabled
	}
	if k.ExpiresAt != nil && !k.ExpiresAt.After(now) {
		return APIKeyInactiveExpired
	}
	if k.QuotaExhausted() {
		return APIKeyInactiveExhausted
	}
	return APIKeyInactiveNone
}

func (k *APIKeyNode) QuotaExhausted() bool {
	return k != nil && k.QuotaUSD > 0 && k.UsedQuota >= k.QuotaUSD
}

var (
	snapshotValue atomic.Value // *Snapshot
	updateMu      sync.Mutex
	refreshGate   sync.RWMutex // optimistic reads in parallel; serialize only retries

	queryRefreshUsers = func(ctx context.Context, db *ent.Client) ([]*ent.User, error) {
		return db.User.Query().All(ctx)
	}
	queryRefreshAPIKeys = func(ctx context.Context, db *ent.Client) ([]*ent.APIKey, error) {
		return db.APIKey.Query().WithUser().All(ctx)
	}
)

func Current() *Snapshot {
	value := snapshotValue.Load()
	if value == nil {
		return nil
	}
	return value.(*Snapshot)
}

// A writer lock at installation alone does not order database reads: an older
// query can finish after a revocation. Build off-lock and retry if another
// writer published since the read started, including updates from other paths.
func refreshSnapshot(ctx context.Context, load func(*Snapshot) (*Snapshot, error)) error {
	// Avoid a burst of overlapping refreshes repeatedly invalidating each
	// other. A retry waits for first-pass readers to drain; normal requests
	// and immediate revocations never take this gate.
	gate := refreshGate.RLocker()
	gate.Lock()
	defer func() { gate.Unlock() }()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		base := Current()
		next, err := load(base)
		if err != nil {
			return err
		}
		updateMu.Lock()
		if err := ctx.Err(); err != nil {
			updateMu.Unlock()
			return err
		}
		if Current() != base {
			updateMu.Unlock()
			if gate != &refreshGate {
				gate.Unlock()
				gate = &refreshGate
				gate.Lock()
			}
			continue
		}
		next.refreshedAt = time.Now()
		snapshotValue.Store(next)
		updateMu.Unlock()
		return nil
	}
}

func RefreshSync(ctx context.Context, db *ent.Client) error {
	if db == nil {
		return nil
	}
	return refreshSnapshot(ctx, func(_ *Snapshot) (*Snapshot, error) {
		tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		next, err := loadSnapshot(ctx, tx.Client())
		if err != nil {
			return nil, err
		}
		return next, tx.Commit()
	})
}

func loadSnapshot(ctx context.Context, db *ent.Client) (*Snapshot, error) {
	groups, err := db.Group.Query().
		WithAllowedUsers(func(q *ent.UserQuery) {
			q.Select(entuser.FieldID)
		}).
		WithAccounts(func(q *ent.AccountQuery) {
			q.Where(accountscope.NotDeleted())
			q.WithProxy()
		}).
		All(ctx)
	if err != nil {
		return nil, err
	}

	users, err := queryRefreshUsers(ctx, db)
	if err != nil {
		return nil, err
	}

	apiKeys, err := queryRefreshAPIKeys(ctx, db)
	if err != nil {
		return nil, err
	}

	next := newEmptySnapshot()
	next.groupsByID = make(map[int]*GroupNode, len(groups))
	next.usersByID = make(map[int]*UserNode, len(users))
	next.apiKeysByID = make(map[int]*APIKeyNode, len(apiKeys))

	for _, user := range users {
		next.usersByID[user.ID] = buildUserNode(user)
	}
	for _, key := range apiKeys {
		next.apiKeysByID[key.ID] = buildAPIKeyNode(key)
	}
	for _, group := range groups {
		putGroupNode(next, buildGroupNode(group))
	}
	return next, nil
}

// A not-found result is also an update and must pass the same version check.
func refreshEntity[T any](ctx context.Context, read func(context.Context) (*T, error), apply func(*Snapshot, *T)) error {
	return refreshSnapshot(ctx, func(base *Snapshot) (*Snapshot, error) {
		item, err := read(ctx)
		if err != nil {
			if !ent.IsNotFound(err) {
				return nil, err
			}
			item = nil
		}
		next := cloneSnapshot(base)
		apply(next, item)
		return next, nil
	})
}

func RefreshGroup(ctx context.Context, db *ent.Client, groupID int) error {
	if db == nil || groupID <= 0 {
		return nil
	}
	read := func(ctx context.Context) (*ent.Group, error) {
		return db.Group.Query().
			Where(entgroup.IDEQ(groupID)).
			WithAllowedUsers(func(q *ent.UserQuery) {
				q.Select(entuser.FieldID)
			}).
			WithAccounts(func(q *ent.AccountQuery) {
				q.Where(accountscope.NotDeleted())
				q.WithProxy()
			}).
			Only(ctx)
	}
	return refreshEntity(ctx, read, func(next *Snapshot, group *ent.Group) {
		if group == nil {
			removeGroupNode(next, groupID)
			return
		}
		putGroupNode(next, buildGroupNode(group))
	})
}

func RemoveGroup(groupID int) {
	if groupID <= 0 {
		return
	}
	updateSnapshot(func(next *Snapshot) {
		removeGroupNode(next, groupID)
	})
}

func RefreshAccount(ctx context.Context, db *ent.Client, accountID int) error {
	if db == nil || accountID <= 0 {
		return nil
	}
	read := func(ctx context.Context) (*ent.Account, error) {
		return accountscope.QueryByID(db, accountID).WithGroups().WithProxy().Only(ctx)
	}
	return refreshEntity(ctx, read, func(next *Snapshot, account *ent.Account) {
		if account == nil {
			removeAccountNode(next, accountID)
			return
		}
		putAccountNode(next, buildAccountNode(account))
	})
}

func RemoveAccount(accountID int) {
	if accountID <= 0 {
		return
	}
	updateSnapshot(func(next *Snapshot) {
		removeAccountNode(next, accountID)
	})
}

func RefreshUser(ctx context.Context, db *ent.Client, userID int) error {
	if db == nil || userID <= 0 {
		return nil
	}
	read := func(ctx context.Context) (*ent.User, error) {
		return db.User.Query().Where(entuser.IDEQ(userID)).
			WithAllowedGroups(func(q *ent.GroupQuery) {
				q.Select(entgroup.FieldID)
			}).Only(ctx)
	}
	return refreshEntity(ctx, read, func(next *Snapshot, user *ent.User) {
		if user == nil {
			removeUserNode(next, userID)
			return
		}
		allowedGroupIDs := make(map[int]struct{}, len(user.Edges.AllowedGroups))
		for _, group := range user.Edges.AllowedGroups {
			allowedGroupIDs[group.ID] = struct{}{}
		}
		next.usersByID[user.ID] = buildUserNode(user)
		replaceAllowedUser(next, user.ID, allowedGroupIDs)
	})
}

func RemoveUser(userID int) {
	if userID <= 0 {
		return
	}
	updateSnapshot(func(next *Snapshot) { removeUserNode(next, userID) })
}

func removeUserNode(next *Snapshot, userID int) {
	delete(next.usersByID, userID)
	replaceAllowedUser(next, userID, nil)
	for keyID, key := range next.apiKeysByID {
		if key.UserID == userID {
			delete(next.apiKeysByID, keyID)
		}
	}
}

func RefreshAPIKey(ctx context.Context, db *ent.Client, keyID int) error {
	if db == nil || keyID <= 0 {
		return nil
	}
	read := func(ctx context.Context) (*ent.APIKey, error) {
		return db.APIKey.Query().Where(entapikey.IDEQ(keyID)).WithUser().Only(ctx)
	}
	return refreshEntity(ctx, read, func(next *Snapshot, key *ent.APIKey) {
		if key == nil {
			delete(next.apiKeysByID, keyID)
			return
		}
		next.apiKeysByID[key.ID] = buildAPIKeyNode(key)
	})
}

func RemoveAPIKey(keyID int) {
	if keyID <= 0 {
		return
	}
	updateSnapshot(func(next *Snapshot) {
		delete(next.apiKeysByID, keyID)
	})
}

func Group(id int) *GroupNode {
	snapshot := Current()
	if snapshot == nil {
		return nil
	}
	return snapshot.groupsByID[id]
}

func GroupsByPlatform(platform string) []*GroupNode {
	snapshot := Current()
	if snapshot == nil {
		return nil
	}
	return snapshot.groupsByPlatform[platform]
}

func User(id int) *UserNode {
	snapshot := Current()
	if snapshot == nil {
		return nil
	}
	return snapshot.usersByID[id]
}

func APIKey(id int) *APIKeyNode {
	snapshot := Current()
	if snapshot == nil {
		return nil
	}
	return snapshot.apiKeysByID[id]
}

// SetSnapshotForTesting replaces the global snapshot for tests and returns a restore callback.
func SetSnapshotForTesting(groups []*ent.Group) func() {
	updateMu.Lock()
	defer updateMu.Unlock()

	previous := Current()
	next := newEmptySnapshot()
	for _, group := range groups {
		putGroupNode(next, buildGroupNode(group))
	}
	snapshotValue.Store(next)
	return func() {
		updateMu.Lock()
		defer updateMu.Unlock()
		if previous == nil {
			snapshotValue.Store(newEmptySnapshot())
			return
		}
		snapshotValue.Store(previous)
	}
}

func (g *GroupNode) AccountsForModel(model string) []*ent.Account {
	if g == nil {
		return nil
	}
	if !g.hasModelConstraints {
		return g.accountRefs
	}
	if !g.modelPolicy.Allows(model) {
		return nil
	}

	var allowedIDs map[int64]struct{}
	if len(g.ModelRouting) > 0 {
		ids := matchModelRouting(g.ModelRouting, model)
		if len(ids) == 0 {
			return nil
		}
		allowedIDs = make(map[int64]struct{}, len(ids))
		for _, id := range ids {
			allowedIDs[id] = struct{}{}
		}
	}

	out := make([]*ent.Account, 0, len(g.Accounts))
	for _, node := range g.Accounts {
		if node == nil || node.Account == nil {
			continue
		}
		if allowedIDs != nil {
			if _, ok := allowedIDs[int64(node.Account.ID)]; !ok {
				continue
			}
		}
		if !g.accountTypeAllows(node, model) {
			continue
		}
		if !node.modelPolicy.Allows(model) {
			continue
		}
		out = append(out, node.Account)
	}
	return out
}

// HasAccountForModel reports whether at least one account can serve model after static policies.
func (g *GroupNode) HasAccountForModel(model string) bool {
	if g == nil {
		return false
	}
	if !g.hasModelConstraints {
		return len(g.accountRefs) > 0
	}
	if !g.modelPolicy.Allows(model) {
		return false
	}

	var allowedIDs map[int64]struct{}
	if len(g.ModelRouting) > 0 {
		ids := matchModelRouting(g.ModelRouting, model)
		if len(ids) == 0 {
			return false
		}
		allowedIDs = make(map[int64]struct{}, len(ids))
		for _, id := range ids {
			allowedIDs[id] = struct{}{}
		}
	}

	for _, node := range g.Accounts {
		if node == nil || node.Account == nil {
			continue
		}
		if allowedIDs != nil {
			if _, ok := allowedIDs[int64(node.Account.ID)]; !ok {
				continue
			}
		}
		if !g.accountTypeAllows(node, model) {
			continue
		}
		if !node.modelPolicy.Allows(model) {
			continue
		}
		return true
	}
	return false
}

func (g *GroupNode) accountTypeAllows(account *AccountNode, model string) bool {
	if len(g.accountTypePolicies) == 0 {
		return true
	}
	for _, policy := range g.accountTypePolicies {
		if !account.matchesCategory(policy.key) {
			continue
		}
		if !policy.policy.Allows(model) {
			return false
		}
	}
	return true
}

func (a *AccountNode) matchesCategory(key string) bool {
	if a == nil || key == "" {
		return false
	}
	normalizedKey := normalizeCategory(key)
	if normalizedKey == "" {
		return false
	}
	for _, category := range a.categoryKeys {
		if category == normalizedKey {
			return true
		}
	}
	return false
}

func updateSnapshot(mutator func(*Snapshot)) {
	updateMu.Lock()
	defer updateMu.Unlock()

	next := cloneSnapshot(Current())
	mutator(next)
	next.refreshedAt = time.Now()
	snapshotValue.Store(next)
}

func newEmptySnapshot() *Snapshot {
	return &Snapshot{
		groupsByID:       make(map[int]*GroupNode),
		groupsByPlatform: make(map[string][]*GroupNode),
		usersByID:        make(map[int]*UserNode),
		apiKeysByID:      make(map[int]*APIKeyNode),
		refreshedAt:      time.Now(),
	}
}

func cloneSnapshot(base *Snapshot) *Snapshot {
	if base == nil {
		return newEmptySnapshot()
	}
	next := &Snapshot{
		groupsByID:       make(map[int]*GroupNode, len(base.groupsByID)),
		groupsByPlatform: make(map[string][]*GroupNode, len(base.groupsByPlatform)),
		usersByID:        make(map[int]*UserNode, len(base.usersByID)),
		apiKeysByID:      make(map[int]*APIKeyNode, len(base.apiKeysByID)),
		refreshedAt:      base.refreshedAt,
	}
	for id, group := range base.groupsByID {
		next.groupsByID[id] = group
	}
	for platform, groups := range base.groupsByPlatform {
		next.groupsByPlatform[platform] = append([]*GroupNode(nil), groups...)
	}
	for id, user := range base.usersByID {
		next.usersByID[id] = user
	}
	for id, key := range base.apiKeysByID {
		next.apiKeysByID[id] = key
	}
	return next
}

func buildGroupNode(group *ent.Group) *GroupNode {
	node := &GroupNode{
		ID:                       group.ID,
		Name:                     group.Name,
		Platform:                 group.Platform,
		RateMultiplier:           group.RateMultiplier,
		IsExclusive:              group.IsExclusive,
		AllowedUsers:             make(map[int]struct{}, len(group.Edges.AllowedUsers)),
		ModelRouting:             cloneModelRouting(group.ModelRouting),
		ModelPolicy:              modelpolicy.Clone(group.ModelPolicy),
		AccountTypeModelPolicies: modelpolicy.CloneMap(group.AccountTypeModelPolicies),
		DispatchDSL:              cloneDispatchDSL(group.DispatchDsl),
		OperationPolicies:        cloneOperationPolicies(group.OperationPolicies),
		PluginSettings:           clonePluginSettings(group.PluginSettings),
		ServiceTier:              group.ServiceTier,
		SortWeight:               group.SortWeight,
		UpdatedAt:                group.UpdatedAt,
	}
	node.modelPolicy = modelpolicy.Compile(node.ModelPolicy)
	node.accountTypePolicies = compileAccountTypePolicies(node.AccountTypeModelPolicies)
	node.DispatchResolver = dispatchresolver.CompileCached(groupDispatchResolverCacheKey(group.ID, group.UpdatedAt), node.DispatchDSL)
	for _, allowed := range group.Edges.AllowedUsers {
		node.AllowedUsers[allowed.ID] = struct{}{}
	}
	accounts := make([]*AccountNode, 0, len(group.Edges.Accounts))
	for _, account := range group.Edges.Accounts {
		accounts = append(accounts, buildAccountNode(account))
	}
	return withAccountNodes(node, accounts)
}

func buildAccountNode(account *ent.Account) *AccountNode {
	policy := account.ModelPolicy
	return &AccountNode{
		Account:      account,
		ModelPolicy:  modelpolicy.Clone(policy),
		modelPolicy:  modelpolicy.Compile(policy),
		categoryKeys: accountCategoryKeys(account),
	}
}

func buildUserNode(user *ent.User) *UserNode {
	return &UserNode{
		ID:             user.ID,
		Email:          user.Email,
		Status:         user.Status,
		Balance:        user.Balance,
		GroupRates:     cloneGroupRates(user.GroupRates),
		MaxConcurrency: user.MaxConcurrency,
	}
}

func buildAPIKeyNode(key *ent.APIKey) *APIKeyNode {
	userID := 0
	if key.Edges.User != nil {
		userID = key.Edges.User.ID
	}
	return &APIKeyNode{
		ID:        key.ID,
		UserID:    userID,
		Status:    key.Status,
		QuotaUSD:  key.QuotaUsd,
		UsedQuota: key.UsedQuota,
		SellRate:  key.SellRate,
		ExpiresAt: key.ExpiresAt,
	}
}

func compileAccountTypePolicies(input map[string]modelpolicy.Policy) []compiledAccountTypePolicy {
	if len(input) == 0 {
		return nil
	}
	policies := make([]compiledAccountTypePolicy, 0, len(input))
	for key, policy := range input {
		compiled := modelpolicy.Compile(policy)
		if !compiled.Restricts() {
			continue
		}
		policies = append(policies, compiledAccountTypePolicy{
			key:    key,
			policy: compiled,
		})
	}
	sort.Slice(policies, func(i, j int) bool {
		return policies[i].key < policies[j].key
	})
	return policies
}

func withAccountNodes(group *GroupNode, accounts []*AccountNode) *GroupNode {
	next := *group
	next.credentialByID = make(map[int]*AccountNode, len(accounts))
	next.credentials = make(map[[2]string]*credentialPool)
	next.Accounts = make([]*AccountNode, 0, len(accounts))
	next.accountRefs = make([]*ent.Account, 0, len(accounts))
	next.hasModelConstraints = len(next.ModelRouting) > 0 ||
		next.modelPolicy.Restricts() ||
		len(next.accountTypePolicies) > 0
	for _, account := range accounts {
		if account == nil || account.Account == nil {
			next.Accounts = append(next.Accounts, account)
			continue
		}
		next.Accounts = append(next.Accounts, account)
		next.accountRefs = append(next.accountRefs, account.Account)
		scope := [2]string{account.Account.Platform, account.Account.Type}
		next.credentialByID[account.Account.ID] = account
		if account.Account.DeletedAt != nil {
			continue
		}
		pool := next.credentials[scope]
		if pool == nil {
			pool = &credentialPool{}
			next.credentials[scope] = pool
		}
		pool.add(account)
		if account.modelPolicy.Restricts() {
			next.hasModelConstraints = true
		}
	}
	for _, pool := range next.credentials {
		pool.compile()
	}
	return &next
}

func putGroupNode(snapshot *Snapshot, group *GroupNode) {
	if snapshot == nil || group == nil {
		return
	}
	removeGroupNode(snapshot, group.ID)
	snapshot.groupsByID[group.ID] = group
	snapshot.groupsByPlatform[group.Platform] = append(snapshot.groupsByPlatform[group.Platform], group)
	sortPlatformGroups(snapshot.groupsByPlatform[group.Platform])
}

func removeGroupNode(snapshot *Snapshot, groupID int) {
	if snapshot == nil {
		return
	}
	old := snapshot.groupsByID[groupID]
	if old == nil {
		return
	}
	delete(snapshot.groupsByID, groupID)
	groups := snapshot.groupsByPlatform[old.Platform]
	for i, group := range groups {
		if group.ID == groupID {
			groups = append(groups[:i], groups[i+1:]...)
			break
		}
	}
	if len(groups) == 0 {
		delete(snapshot.groupsByPlatform, old.Platform)
	} else {
		snapshot.groupsByPlatform[old.Platform] = groups
	}
}

func putAccountNode(snapshot *Snapshot, account *AccountNode) {
	if snapshot == nil || account == nil || account.Account == nil {
		return
	}
	groupIDs := accountGroupIDSet(account.Account)
	changedGroups := make([]*GroupNode, 0, len(groupIDs)+1)
	for groupID, group := range snapshot.groupsByID {
		_, linked := groupIDs[groupID]
		accounts, changed := replaceAccountNode(group.Accounts, account, linked)
		if changed {
			changedGroups = append(changedGroups, withAccountNodes(group, accounts))
		}
	}
	for _, group := range changedGroups {
		putGroupNode(snapshot, group)
	}
}

func removeAccountNode(snapshot *Snapshot, accountID int) {
	if snapshot == nil || accountID <= 0 {
		return
	}
	var changedGroups []*GroupNode
	for _, group := range snapshot.groupsByID {
		accounts, changed := removeAccountFromNodes(group.Accounts, accountID)
		if changed {
			changedGroups = append(changedGroups, withAccountNodes(group, accounts))
		}
	}
	for _, group := range changedGroups {
		putGroupNode(snapshot, group)
	}
}

func replaceAccountNode(accounts []*AccountNode, account *AccountNode, include bool) ([]*AccountNode, bool) {
	for i, existing := range accounts {
		if existing == nil || existing.Account == nil || existing.Account.ID != account.Account.ID {
			continue
		}
		if !include {
			next := append([]*AccountNode(nil), accounts[:i]...)
			next = append(next, accounts[i+1:]...)
			return next, true
		}
		next := append([]*AccountNode(nil), accounts...)
		next[i] = account
		return next, true
	}
	if !include {
		return accounts, false
	}
	next := append([]*AccountNode(nil), accounts...)
	next = append(next, account)
	return next, true
}

func removeAccountFromNodes(accounts []*AccountNode, accountID int) ([]*AccountNode, bool) {
	for i, existing := range accounts {
		if existing == nil || existing.Account == nil || existing.Account.ID != accountID {
			continue
		}
		next := append([]*AccountNode(nil), accounts[:i]...)
		next = append(next, accounts[i+1:]...)
		return next, true
	}
	return accounts, false
}

func accountGroupIDSet(account *ent.Account) map[int]struct{} {
	groupIDs := make(map[int]struct{}, len(account.Edges.Groups))
	for _, group := range account.Edges.Groups {
		groupIDs[group.ID] = struct{}{}
	}
	return groupIDs
}

func replaceAllowedUser(snapshot *Snapshot, userID int, allowedGroupIDs map[int]struct{}) {
	var changedGroups []*GroupNode
	for _, group := range snapshot.groupsByID {
		_, shouldAllow := allowedGroupIDs[group.ID]
		_, allowed := group.AllowedUsers[userID]
		if shouldAllow == allowed {
			continue
		}
		next := *group
		next.AllowedUsers = cloneAllowedUsers(group.AllowedUsers)
		if shouldAllow {
			next.AllowedUsers[userID] = struct{}{}
		} else {
			delete(next.AllowedUsers, userID)
		}
		changedGroups = append(changedGroups, &next)
	}
	for _, group := range changedGroups {
		putGroupNode(snapshot, group)
	}
}

func sortPlatformGroups(groups []*GroupNode) {
	sort.Slice(groups, func(i, j int) bool {
		a := groups[i]
		b := groups[j]
		if a.SortWeight != b.SortWeight {
			return a.SortWeight > b.SortWeight
		}
		return a.ID < b.ID
	})
}

func accountCategoryKeys(account *ent.Account) []string {
	if account == nil {
		return nil
	}
	seen := make(map[string]struct{}, 8)
	var keys []string
	typeKey := normalizeCategory(account.Type)
	addNormalized := func(value string) {
		key := normalizeCategory(value)
		if key == "" {
			return
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	addCategoryValue := func(value string) {
		// The oauth policy key is reserved for Unknown on every platform. A legacy
		// account_type/plan alias must not enable it for known plans or API keys.
		if normalizeCategory(value) == "oauth" {
			return
		}
		replacement, aliases := accountCategoryMapping(value)
		if replacement != "" {
			addNormalized(replacement)
			return
		}
		addNormalized(value)
		for _, alias := range aliases {
			addNormalized(alias)
		}
	}
	if typeKey != "oauth" {
		addNormalized(account.Type)
	}
	for _, key := range categoryCredentialKeys() {
		addCategoryValue(account.Credentials[key])
		addCategoryValue(extraString(account.Extra, key))
	}
	if typeKey == "oauth" {
		filters := accountPlanFilters(account.Platform)
		unknownKey := "plan_type"
		for _, filter := range filters {
			if filter.Key == "unknown" {
				unknownKey = filter.CredentialKey
				break
			}
		}
		knownPlan := false
		for _, filter := range filters {
			if !filter.MatchesValue(account.Credentials[filter.CredentialKey]) {
				continue
			}
			addNormalized(filter.Key)
			if filter.CredentialKey == unknownKey {
				knownPlan = true
			}
		}
		if !knownPlan {
			addNormalized(account.Type)
		}
	}
	return keys
}

func categoryCredentialKeys() []string {
	return []string{
		"plan_type",
		"plan",
		"account_type",
		"account_category",
		"subscription_type",
	}
}

func normalizeCategory(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var builder strings.Builder
	builder.Grow(len(value))
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

// accountCategoryMapping 使用统一套餐规范化后返回替换类别或普通别名。
// replacement 非空时调用方只保留该类别；aliases 仅在不替换时使用。
func accountCategoryMapping(value string) (string, []string) {
	category := plantype.RoutingCategory(value)
	if category == plantype.Team {
		return plantype.Team, nil
	}
	if _, ok := knownAccountCategories[category]; ok {
		return "", []string{category}
	}
	return "", nil
}

func extraString(extra map[string]interface{}, key string) string {
	if len(extra) == 0 {
		return ""
	}
	value, ok := extra[key]
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

func cloneAllowedUsers(input map[int]struct{}) map[int]struct{} {
	cloned := make(map[int]struct{}, len(input))
	for key := range input {
		cloned[key] = struct{}{}
	}
	return cloned
}

func cloneGroupRates(input map[int64]float64) map[int64]float64 {
	if input == nil {
		return nil
	}
	cloned := make(map[int64]float64, len(input))
	for key, value := range input {
		cloned[key] = value
	}
	return cloned
}

func cloneModelRouting(input map[string][]int64) map[string][]int64 {
	if input == nil {
		return nil
	}
	cloned := make(map[string][]int64, len(input))
	for key, value := range input {
		cloned[key] = append([]int64(nil), value...)
	}
	return cloned
}

func cloneDispatchDSL(input sdk.DispatchDSL) sdk.DispatchDSL {
	if len(input.Rules) == 0 {
		return sdk.DispatchDSL{}
	}
	cloned := sdk.DispatchDSL{Rules: make([]sdk.DispatchRule, 0, len(input.Rules))}
	for _, rule := range input.Rules {
		next := rule
		if len(rule.Candidates) > 0 {
			next.Candidates = append([]sdk.DispatchCandidate(nil), rule.Candidates...)
		}
		if len(rule.When.Methods) > 0 {
			next.When.Methods = append([]string(nil), rule.When.Methods...)
		}
		if len(rule.When.Paths) > 0 {
			next.When.Paths = append([]string(nil), rule.When.Paths...)
		}
		if len(rule.When.PathPrefixes) > 0 {
			next.When.PathPrefixes = append([]string(nil), rule.When.PathPrefixes...)
		}
		if len(rule.When.Models) > 0 {
			next.When.Models = append([]string(nil), rule.When.Models...)
		}
		if len(rule.When.ModelPrefixes) > 0 {
			next.When.ModelPrefixes = append([]string(nil), rule.When.ModelPrefixes...)
		}
		if len(rule.When.ModelSuffixes) > 0 {
			next.When.ModelSuffixes = append([]string(nil), rule.When.ModelSuffixes...)
		}
		cloned.Rules = append(cloned.Rules, next)
	}
	return cloned
}

func cloneOperationPolicies(input map[string]bool) map[string]bool {
	if input == nil {
		return nil
	}
	cloned := make(map[string]bool, len(input))
	for key, value := range input {
		cloned[key] = value
	}
	return cloned
}

func clonePluginSettings(input map[string]map[string]string) map[string]map[string]string {
	if input == nil {
		return nil
	}
	cloned := make(map[string]map[string]string, len(input))
	for plugin, settings := range input {
		if len(settings) == 0 {
			continue
		}
		next := make(map[string]string, len(settings))
		for key, value := range settings {
			next[key] = value
		}
		cloned[plugin] = next
	}
	return cloned
}

func matchModelRouting(routing map[string][]int64, model string) []int64 {
	if ids, ok := routing[model]; ok {
		return ids
	}
	for pattern, ids := range routing {
		if matched, _ := filepath.Match(pattern, model); matched {
			return ids
		}
	}
	return nil
}

func groupDispatchResolverCacheKey(groupID int, updatedAt time.Time) string {
	return "group:" + strconv.Itoa(groupID) + ":" + strconv.FormatInt(updatedAt.UnixNano(), 10)
}
