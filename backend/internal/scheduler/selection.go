package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/ent/account"
	"github.com/DevilGenius/airgate-core/internal/monitoring"
	"github.com/DevilGenius/airgate-core/internal/plantype"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
)

// SelectAccount 选一个可用账户。流程：
//
//	模型路由 → 状态过滤 → 软约束过滤（RPM / window / session）→
//	硬续链亲和 → 同优先级软粘连 → 负载均衡。
//
// excludeIDs 为 failover 时已尝试过的账户。
func (s *Scheduler) SelectAccount(ctx context.Context, platform, model string, userID, groupID int, sessionID string, excludeIDs ...int) (*ent.Account, error) {
	return s.SelectAccountWithOptions(ctx, platform, model, userID, groupID, sessionID, AccountSelectionOptions{}, excludeIDs...)
}

type AccountSelectionOptions struct {
	APIKeyID                    int
	PreviousResponseID          string
	RequireContinuationAffinity bool
	GroupNameSnapshot           string
	// PreferDifferentAccountType 是 failover 的尽力偏好：存在其它正常可用类型时，
	// 只在其它类型中选号；只有当前类型可用时自动回退，不会制造无账号错误。
	PreferDifferentAccountType string
}

// SelectAccountWithOptions 在常规调度前优先按 previous_response_id 命中原账号。
// RequireContinuationAffinity=true 时，请求不是自包含重放，previous_response_id 或 session sticky
// 都是硬亲和，不能被 priority 覆盖。普通 session sticky 只在当前可用最高优先级层内生效。
func (s *Scheduler) SelectAccountWithOptions(ctx context.Context, platform, model string, userID, groupID int, sessionID string, opts AccountSelectionOptions, excludeIDs ...int) (selected *ent.Account, err error) {
	defer func() {
		if errors.Is(err, ErrNoAvailableAccount) {
			s.recordNoAvailableAccount(ctx, platform, model, userID, groupID, sessionID, opts, excludeIDs)
		}
	}()

	candidates, err := s.routeAccounts(platform, model, groupID)
	if err != nil {
		return nil, err
	}
	if candidates = excludeAccounts(candidates, excludeIDs); len(candidates) == 0 {
		return nil, ErrNoAvailableAccount
	}
	return s.selectCandidates(ctx, platform, model, userID, groupID, sessionID, opts, candidates)
}

// SelectAuthorizedAccounts applies scheduling only. The caller has already
// intersected published channel scope with live group/account authorization;
// do not apply the old group platform, model mapping or dispatch DSL again.
func (s *Scheduler) SelectAuthorizedAccounts(ctx context.Context, platform, model string, userID, groupID int, sessionID string, opts AccountSelectionOptions, candidates []*ent.Account) (*ent.Account, error) {
	if len(candidates) == 0 {
		return nil, ErrNoAvailableAccount
	}
	seen := make(map[int]bool, len(candidates))
	for _, a := range candidates {
		if a == nil || a.ID <= 0 || a.Platform != platform || a.DeletedAt != nil || seen[a.ID] {
			return nil, errors.New("invalid authorized account pool")
		}
		seen[a.ID] = true
	}
	return s.selectCandidates(ctx, platform, model, userID, groupID, sessionID, opts, candidates)
}

// CheckAuthorizedAccount rechecks current health immediately before admission.
// It does not acquire root-request concurrency or perform generation retries.
func (s *Scheduler) CheckAuthorizedAccount(ctx context.Context, a *ent.Account, model string, continuation bool) error {
	if s == nil || a == nil || a.DeletedAt != nil {
		return ErrNoAvailableAccount
	}
	snapshot := s.loadedSelectionSnapshot(ctx, []*ent.Account{a}, model, time.Now())
	if snapshot.err != nil {
		return snapshot.err
	}
	result := s.checkSchedulabilityResult(ctx, a, model, time.Now(), continuation, snapshot)
	if (continuation && result.hardAffinity == NotSchedulable) || (!continuation && result.normal == NotSchedulable) {
		return ErrNoAvailableAccount
	}
	return nil
}

func (s *Scheduler) selectCandidates(ctx context.Context, platform, model string, userID, groupID int, sessionID string, opts AccountSelectionOptions, candidates []*ent.Account) (selected *ent.Account, err error) {
	now := time.Now()
	if previousResponseID := strings.TrimSpace(opts.PreviousResponseID); previousResponseID != "" && s.responseAffinity != nil {
		if selected, handled, err := s.selectPreviousResponseAffinity(ctx, platform, model, userID, groupID, sessionID, candidates, opts, previousResponseID, now); handled {
			return selected, err
		}
	}

	snapshot := s.loadedSelectionSnapshot(ctx, candidates, model, now)
	if snapshot.err != nil {
		return nil, snapshot.err
	}
	var normalCandidates, stickyCandidates []*ent.Account
	capacityBlocked := false
	if !opts.RequireContinuationAffinity {
		normalCandidates = make([]*ent.Account, 0, len(candidates))
		stickyCandidates = make([]*ent.Account, 0, len(candidates))
	}
	var hardAffinityCandidates []*ent.Account
	if opts.RequireContinuationAffinity {
		hardAffinityCandidates = make([]*ent.Account, 0, len(candidates))
	}
	for _, acc := range candidates {
		result := s.checkSchedulabilityResult(ctx, acc, model, now, opts.RequireContinuationAffinity, snapshot)
		capacityBlocked = capacityBlocked || (acc.SchedulingWeight > 0 && result.capacityBlocked)
		if !opts.RequireContinuationAffinity {
			switch result.normal {
			case Normal:
				normalCandidates = append(normalCandidates, acc)
				stickyCandidates = append(stickyCandidates, acc)
			case StickyOnly:
				stickyCandidates = append(stickyCandidates, acc)
			}
		}
		if opts.RequireContinuationAffinity && result.hardAffinity != NotSchedulable {
			hardAffinityCandidates = append(hardAffinityCandidates, acc)
		}
	}
	if opts.RequireContinuationAffinity {
		if sessionID != "" {
			if accountID, found := s.sticky.Get(ctx, userID, platform, sessionID); found {
				if acc := findAccountByID(hardAffinityCandidates, accountID); acc != nil {
					s.sticky.Set(ctx, userID, platform, sessionID, accountID)
					return acc, nil
				}
				return nil, continuationBlockedError(candidates, accountID)
			}
		}
		return nil, ErrContinuationAffinityMissing
	}

	// 续链请求的 session sticky 是硬亲和；普通 session sticky 只是软粘连，
	// 低优先级旧账号不能抢过当前可用最高优先级账号。
	if sessionID != "" {
		if accountID, found := s.sticky.Get(ctx, userID, platform, sessionID); found {
			stickyNormal, stickyPool := s.selectionCandidatePools(normalCandidates, stickyCandidates, platform, model, opts.PreferDifferentAccountType, now)
			if acc := selectSoftStickyAccount(softStickyCandidates(stickyNormal, stickyPool), accountID); acc != nil {
				s.sticky.Set(ctx, userID, platform, sessionID, accountID)
				return acc, nil
			}
		}
	}

	// 零权重只允许复用已有绑定。新分配在类型偏好、优先级及模型质量分层前
	// 排除零权重，避免它们阻挡仍可接收新流量的兜底账号。
	normalSelectionCandidates, stickySelectionCandidates := s.selectionCandidatePools(
		positiveWeightCandidates(normalCandidates), positiveWeightCandidates(stickyCandidates),
		platform, model, opts.PreferDifferentAccountType, now,
	)
	if len(normalSelectionCandidates) == 0 {
		// 没有 Normal 但可能有 StickyOnly 兜底（如 degraded 账号）
		if len(stickySelectionCandidates) == 0 {
			if capacityBlocked {
				return nil, ErrAccountCapacityExhausted
			}
			return nil, ErrNoAvailableAccount
		}
		selected = s.selectByWeight(ctx, stickySelectionCandidates, snapshot)
		if selected == nil {
			return nil, ErrNoAvailableAccount
		}
		slog.Warn("scheduler_fallback_degraded_account",
			sdk.LogFieldAccountID, selected.ID,
			sdk.LogFieldPlatform, platform,
			sdk.LogFieldModel, model,
		)
		return s.maybeRegisterSession(ctx, selected, userID, platform, sessionID, stickySelectionCandidates, snapshot)
	}

	selected = s.selectByWeight(ctx, normalSelectionCandidates, snapshot)
	if selected == nil {
		return nil, ErrNoAvailableAccount
	}
	return s.maybeRegisterSession(ctx, selected, userID, platform, sessionID, normalSelectionCandidates, snapshot)
}

// selectionCandidatePools applies the same layering policy to the supplied
// eligible pools. Sticky reuse includes zero weights; new allocation does not.
func (s *Scheduler) selectionCandidatePools(normalCandidates, stickyCandidates []*ent.Account, platform, model, previousType string, now time.Time) ([]*ent.Account, []*ent.Account) {
	normalCandidates, stickyCandidates = preferDifferentAccountTypeCandidates(
		normalCandidates,
		stickyCandidates,
		previousType,
	)

	// 先保留优先级的正/负应急层不变量，再在当前层内应用模型质量软降级。
	// 负优先级是显式储备层：只要仍有非负候选，就不能因为非负账号被降级
	// 而提前启用负优先级账号。
	normalCandidates, stickyCandidates = prioritySelectionCandidates(normalCandidates, stickyCandidates)

	// 模型质量降级是软降级：不改变账号持久化 Priority，也不把账号标记为不可用。
	// 普通请求优先使用健康候选；只有健康 Normal 候选为空时才使用降级候选。
	qualityModel := normalizeSuccessRateModel(model)
	normalHealthy, normalDemoted := s.splitModelQualityCandidates(normalCandidates, qualityModel, now)
	stickyHealthy, stickyDemoted := s.splitModelQualityCandidates(stickyCandidates, qualityModel, now)
	warnModelQualityDemotions(platform, qualityModel, now, normalDemoted, stickyDemoted)
	if len(normalHealthy) > 0 {
		normalCandidates = normalHealthy
	} else {
		normalCandidates = normalDemoted
	}
	if len(stickyHealthy) > 0 {
		stickyCandidates = stickyHealthy
	} else {
		stickyCandidates = stickyDemoted
	}
	// normal 原本是 sticky 的子集；质量分层后，健康 StickyOnly 账号可能让
	// stickyHealthy 不包含已降级的 normal 账号，因此在这里显式恢复该契约。
	// 没有任何降级时直接跳过扫描，保持默认关闭路径的额外成本为零。
	if len(normalDemoted) > 0 || len(stickyDemoted) > 0 {
		stickyCandidates = ensureNormalCandidatesInSticky(normalCandidates, stickyCandidates)
	}

	return normalCandidates, stickyCandidates
}

// positiveWeightCandidates does not mutate the original sticky candidate pool.
func positiveWeightCandidates(candidates []*ent.Account) []*ent.Account {
	for i, acc := range candidates {
		if acc.SchedulingWeight > 0 {
			continue
		}
		filtered := make([]*ent.Account, 0, len(candidates)-1)
		filtered = append(filtered, candidates[:i]...)
		for _, candidate := range candidates[i+1:] {
			if candidate.SchedulingWeight > 0 {
				filtered = append(filtered, candidate)
			}
		}
		return filtered
	}
	return candidates
}

func (s *Scheduler) splitModelQualityCandidates(candidates []*ent.Account, normalizedModel string, now time.Time) (healthy, demoted []*ent.Account) {
	if len(candidates) == 0 {
		return nil, nil
	}
	if s == nil || s.modelSuccessRate == nil || normalizedModel == "" {
		return candidates, nil
	}
	qualityEnabled := false
	for _, acc := range candidates {
		if acc != nil && acc.ModelDowngradeThreshold > 0 {
			qualityEnabled = true
			break
		}
	}
	if !qualityEnabled {
		return candidates, nil
	}
	healthy = make([]*ent.Account, 0, len(candidates))
	demoted = make([]*ent.Account, 0, len(candidates))
	for _, acc := range candidates {
		if acc == nil {
			continue
		}
		if s.modelSuccessRate != nil && s.modelSuccessRate.isDemotedAt(acc.ID, normalizedModel, acc.ModelDowngradeThreshold, now) {
			demoted = append(demoted, acc)
			continue
		}
		healthy = append(healthy, acc)
	}
	return healthy, demoted
}

func ensureNormalCandidatesInSticky(normalCandidates, stickyCandidates []*ent.Account) []*ent.Account {
	if len(normalCandidates) == 0 {
		return stickyCandidates
	}
	seen := make(map[int]struct{}, len(stickyCandidates)+len(normalCandidates))
	for _, account := range stickyCandidates {
		if account != nil {
			seen[account.ID] = struct{}{}
		}
	}
	var merged []*ent.Account
	for _, normal := range normalCandidates {
		if normal == nil {
			continue
		}
		if _, exists := seen[normal.ID]; exists {
			continue
		}
		if merged == nil {
			merged = append(make([]*ent.Account, 0, len(stickyCandidates)+len(normalCandidates)), stickyCandidates...)
		}
		merged = append(merged, normal)
		seen[normal.ID] = struct{}{}
	}
	if merged == nil {
		return stickyCandidates
	}
	return merged
}

func warnModelQualityDemotions(platform, model string, now time.Time, pools ...[]*ent.Account) {
	if model == "" {
		return
	}
	hasDemotion := false
	for _, pool := range pools {
		for _, acc := range pool {
			if acc != nil {
				hasDemotion = true
				break
			}
		}
		if hasDemotion {
			break
		}
	}
	if !hasDemotion {
		return
	}
	seen := make(map[int]struct{})
	for _, pool := range pools {
		for _, acc := range pool {
			if acc == nil {
				continue
			}
			if _, ok := seen[acc.ID]; ok {
				continue
			}
			seen[acc.ID] = struct{}{}
			slog.Warn("scheduler_model_account_demotion",
				sdk.LogFieldAccountID, acc.ID,
				sdk.LogFieldPlatform, platform,
				sdk.LogFieldModel, model,
				"threshold", acc.ModelDowngradeThreshold,
				"bucket_id", modelSuccessRateBucketID(acc.ID, now),
			)
		}
	}
}

func (s *Scheduler) recordNoAvailableAccount(ctx context.Context, platform, model string, userID, groupID int, sessionID string, opts AccountSelectionOptions, excludeIDs []int) {
	if s == nil || s.state == nil || s.state.monitor == nil {
		return
	}
	if len(excludeIDs) > 0 {
		return
	}
	subjectID := platform
	if groupID > 0 {
		subjectID = strconv.Itoa(groupID)
	}
	detail := map[string]interface{}{
		"exclude_count": len(excludeIDs),
		"group_id":      groupID,
		"model":         model,
		"platform":      platform,
	}
	if opts.GroupNameSnapshot != "" {
		detail["group_name"] = opts.GroupNameSnapshot
	}
	if userID > 0 {
		detail["user_id"] = userID
	}
	if sessionID != "" {
		detail["has_session"] = true
	}
	if opts.PreviousResponseID != "" {
		detail["has_previous_response_id"] = true
	}
	if opts.RequireContinuationAffinity {
		detail["require_continuation_affinity"] = true
	}
	s.state.monitor.Record(ctx, monitoring.EventInput{
		Type:        monitoring.TypeSchedulerError,
		Severity:    monitoring.SeverityError,
		Source:      monitoring.SourceScheduler,
		SubjectType: monitoring.SubjectScheduler,
		SubjectID:   subjectID,
		Platform:    platform,
		ErrorCode:   "no_available_account",
		Title:       "No available account",
		Message:     "Scheduler could not find an available upstream account",
		Detail:      detail,
	})
}

func (s *Scheduler) selectPreviousResponseAffinity(
	ctx context.Context,
	platform string,
	model string,
	userID int,
	groupID int,
	sessionID string,
	candidates []*ent.Account,
	opts AccountSelectionOptions,
	previousResponseID string,
	now time.Time,
) (*ent.Account, bool, error) {
	accountID, found := s.responseAffinity.Get(ctx, groupID, platform, previousResponseID, userID, opts.APIKeyID)
	if !found {
		return nil, true, ErrContinuationAffinityMissing
	}
	acc := findAccountByID(candidates, accountID)
	if acc == nil {
		if opts.RequireContinuationAffinity {
			return nil, true, ErrContinuationAffinityMissing
		}
		return nil, true, ErrPreviousResponseAffinitySkip
	}

	result := s.checkSchedulabilityForAccount(ctx, acc, model, now, opts.RequireContinuationAffinity)
	if opts.RequireContinuationAffinity {
		if result.hardAffinity != NotSchedulable {
			s.refreshPreviousResponseAffinity(ctx, groupID, platform, previousResponseID, accountID, userID, sessionID, opts.APIKeyID)
			return acc, true, nil
		}
		return nil, true, continuationBlockedError(candidates, accountID)
	}
	if result.normal == NotSchedulable {
		return nil, true, ErrPreviousResponseAffinitySkip
	}
	if s.softPreviousResponseAffinityAllowed(ctx, candidates, acc, result.normal, model, now) {
		s.refreshPreviousResponseAffinity(ctx, groupID, platform, previousResponseID, accountID, userID, sessionID, opts.APIKeyID)
		return acc, true, nil
	}
	// 被当前最高优先级可用层阻挡时直接交给 forwarder 恢复：删除 previous_response_id
	// 后重新进入正常调度。这里不复用快路径的局部 snapshot，避免跨恢复路径传递易过期状态。
	return nil, true, ErrPreviousResponseAffinitySkip
}

func (s *Scheduler) refreshPreviousResponseAffinity(ctx context.Context, groupID int, platform, previousResponseID string, accountID int, userID int, sessionID string, keyID int) {
	s.responseAffinity.Refresh(ctx, groupID, platform, previousResponseID, accountID, userID, keyID)
	if sessionID != "" {
		s.sticky.Set(ctx, userID, platform, sessionID, accountID)
	}
}

func (s *Scheduler) checkSchedulabilityForAccount(ctx context.Context, acc *ent.Account, model string, now time.Time, needHardAffinity bool) schedulabilityResult {
	snapshot := s.loadedSelectionSnapshot(ctx, []*ent.Account{acc}, model, now)
	return s.checkSchedulabilityResult(ctx, acc, model, now, needHardAffinity, snapshot)
}

func (s *Scheduler) softPreviousResponseAffinityAllowed(ctx context.Context, candidates []*ent.Account, affinity *ent.Account, affinitySched Schedulability, model string, now time.Time) bool {
	competitors := softAffinityCompetitors(candidates, affinity, affinitySched)
	if len(competitors) == 0 {
		return true
	}
	snapshot := s.loadedSelectionSnapshot(ctx, competitors, model, now)
	if snapshot.err != nil {
		return false
	}
	for _, acc := range competitors {
		result := s.checkSchedulabilityResult(ctx, acc, model, now, false, snapshot)
		if softAffinityCompetitorBlocks(affinity, affinitySched, acc, result.normal) {
			return false
		}
	}
	return true
}

// softAffinityCompetitors 只保留可能阻挡 soft affinity 的账号：
//   - affinity >= 0 且 Normal：非负、更高优先级账号
//   - affinity >= 0 且 StickyOnly：非负账号；同级或低级 StickyOnly 后续不会阻挡
//   - affinity < 0 且 Normal：所有非负账号，以及更高优先级的负数账号
//   - affinity < 0 且 StickyOnly：所有非负和负数账号；负数 Normal 即使优先级更低也会阻挡
//
// 最终是否阻挡由 softAffinityCompetitorBlocks 按实际 schedulability 判断。
func softAffinityCompetitors(candidates []*ent.Account, affinity *ent.Account, affinitySched Schedulability) []*ent.Account {
	if affinity == nil {
		return nil
	}
	out := make([]*ent.Account, 0, len(candidates))
	for _, acc := range candidates {
		if acc == nil || acc.ID == affinity.ID {
			continue
		}
		if affinity.Priority >= 0 {
			if acc.Priority < 0 {
				continue
			}
			if affinitySched == Normal && acc.Priority <= affinity.Priority {
				continue
			}
			out = append(out, acc)
			continue
		}
		if affinitySched == Normal && acc.Priority < 0 && acc.Priority <= affinity.Priority {
			continue
		}
		out = append(out, acc)
	}
	return out
}

func softAffinityCompetitorBlocks(affinity *ent.Account, affinitySched Schedulability, competitor *ent.Account, competitorSched Schedulability) bool {
	if affinity == nil || competitor == nil || competitorSched == NotSchedulable {
		return false
	}
	if affinity.Priority >= 0 {
		if competitor.Priority < 0 {
			return false
		}
		if affinitySched == Normal {
			return competitorSched == Normal && competitor.Priority > affinity.Priority
		}
		return competitorSched == Normal || (competitorSched == StickyOnly && competitor.Priority > affinity.Priority)
	}
	if competitor.Priority >= 0 {
		return competitorSched == Normal || competitorSched == StickyOnly
	}
	if affinitySched == Normal {
		return competitorSched == Normal && competitor.Priority > affinity.Priority
	}
	return competitorSched == Normal || (competitorSched == StickyOnly && competitor.Priority > affinity.Priority)
}

func continuationBlockedError(candidates []*ent.Account, accountID int) error {
	if findAccountByID(candidates, accountID) != nil {
		return ErrContinuationCapacityExceeded
	}
	return ErrContinuationAffinityMissing
}

func findAccountByID(candidates []*ent.Account, accountID int) *ent.Account {
	if accountID <= 0 {
		return nil
	}
	for _, acc := range candidates {
		if acc != nil && acc.ID == accountID {
			return acc
		}
	}
	return nil
}

func softStickyCandidates(normalCandidates, stickyCandidates []*ent.Account) []*ent.Account {
	normalPool, stickyPool := prioritySelectionCandidates(normalCandidates, stickyCandidates)
	if len(normalPool) > 0 {
		return normalPool
	}
	return stickyPool
}

func prioritySelectionCandidates(normalCandidates, stickyCandidates []*ent.Account) ([]*ent.Account, []*ent.Account) {
	normalNonNegative := filterPriorityCandidates(normalCandidates, false)
	stickyNonNegative := filterPriorityCandidates(stickyCandidates, false)
	if len(normalNonNegative) > 0 || len(stickyNonNegative) > 0 {
		return normalNonNegative, stickyNonNegative
	}
	return filterPriorityCandidates(normalCandidates, true), filterPriorityCandidates(stickyCandidates, true)
}

func filterPriorityCandidates(candidates []*ent.Account, negative bool) []*ent.Account {
	filtered := make([]*ent.Account, 0, len(candidates))
	for _, acc := range candidates {
		if acc == nil {
			continue
		}
		if (acc.Priority < 0) == negative {
			filtered = append(filtered, acc)
		}
	}
	return filtered
}

func selectSoftStickyAccount(candidates []*ent.Account, accountID int) *ent.Account {
	acc := findAccountByID(candidates, accountID)
	if acc == nil {
		return nil
	}
	maxPriority := acc.Priority
	for _, candidate := range candidates {
		if candidate != nil && candidate.Priority > maxPriority {
			maxPriority = candidate.Priority
		}
	}
	if acc.Priority != maxPriority {
		return nil
	}
	return acc
}

// excludeAccounts 过滤掉 excludeIDs 中的账号（failover 已尝试过的）。
func excludeAccounts(candidates []*ent.Account, excludeIDs []int) []*ent.Account {
	if len(excludeIDs) == 0 {
		return candidates
	}
	excludeSet := make(map[int]struct{}, len(excludeIDs))
	for _, id := range excludeIDs {
		excludeSet[id] = struct{}{}
	}
	filtered := make([]*ent.Account, 0, len(candidates))
	for _, acc := range candidates {
		if _, excluded := excludeSet[acc.ID]; !excluded {
			filtered = append(filtered, acc)
		}
	}
	return filtered
}

// AccountFailoverType 返回账号轮换使用的重试类型标识。
// OAuth 账号优先使用套餐字段；Team 类别中的 team / k12 / prolite 统一为 team，
// 第三次 failover 不在这三种套餐之间做伪类型切换。其它账号至少按实体 Type 区分。
func AccountFailoverType(acc *ent.Account) string {
	if acc == nil {
		return ""
	}
	baseType := normalizeFailoverAccountType(acc.Type)
	for _, key := range []string{"plan_type", "plan", "account_type", "account_category", "subscription_type"} {
		value := strings.TrimSpace(acc.Credentials[key])
		if value == "" {
			value = strings.TrimSpace(ExtraString(acc.Extra, key))
		}
		subtype := normalizeFailoverAccountType(value)
		if subtype == "" || subtype == baseType {
			continue
		}
		if baseType == "" {
			return subtype
		}
		return baseType + ":" + subtype
	}
	return baseType
}

func normalizeFailoverAccountType(value string) string {
	return plantype.Compact(plantype.RoutingCategory(value))
}

func preferDifferentAccountTypeCandidates(normalCandidates, stickyCandidates []*ent.Account, previousType string) ([]*ent.Account, []*ent.Account) {
	previousType = strings.TrimSpace(previousType)
	if previousType == "" {
		return normalCandidates, stickyCandidates
	}

	preferredNormal := filterDifferentAccountType(normalCandidates, previousType)
	if len(preferredNormal) > 0 {
		return preferredNormal, filterDifferentAccountType(stickyCandidates, previousType)
	}
	// 不用其它类型的 StickyOnly 账号抢占当前类型的 Normal 账号；只有本来就没有
	// Normal 候选时，才在 StickyOnly 兜底池中应用类型偏好。
	if len(normalCandidates) == 0 {
		if preferredSticky := filterDifferentAccountType(stickyCandidates, previousType); len(preferredSticky) > 0 {
			return normalCandidates, preferredSticky
		}
	}
	return normalCandidates, stickyCandidates
}

func filterDifferentAccountType(candidates []*ent.Account, previousType string) []*ent.Account {
	filtered := make([]*ent.Account, 0, len(candidates))
	for _, acc := range candidates {
		candidateType := AccountFailoverType(acc)
		if candidateType != "" && candidateType != previousType {
			filtered = append(filtered, acc)
		}
	}
	return filtered
}

// maybeRegisterSession 有 sessionID 时登记会话；session 数超限换一个候选重试。
func (s *Scheduler) maybeRegisterSession(ctx context.Context, selected *ent.Account, userID int, platform, sessionID string, pool []*ent.Account, snapshot *selectionSnapshot) (*ent.Account, error) {
	if sessionID == "" {
		return selected, nil
	}
	if s.RegisterSession(ctx, selected.ID, sessionID, selected.Extra) {
		s.sticky.Set(ctx, userID, platform, sessionID, selected.ID)
		return selected, nil
	}
	retry := pool[:0]
	for _, acc := range pool {
		if acc.ID != selected.ID {
			retry = append(retry, acc)
		}
	}
	if len(retry) == 0 {
		return nil, ErrNoAvailableAccount
	}
	selected = s.selectByWeight(ctx, retry, snapshot)
	if selected == nil || !s.RegisterSession(ctx, selected.ID, sessionID, selected.Extra) {
		return nil, ErrNoAvailableAccount
	}
	s.sticky.Set(ctx, userID, platform, sessionID, selected.ID)
	return selected, nil
}

// routeAccounts 从 RouteGraph 取分组账号并应用静态模型策略。
// RouteGraph 是调度热路径的权威来源；miss 表示启动快照未就绪或分组不存在。
func (s *Scheduler) routeAccounts(platform, model string, groupID int) ([]*ent.Account, error) {
	groupNode := routegraph.Group(groupID)
	if groupNode == nil {
		return nil, ErrGroupNotFound
	}
	if groupNode.Platform != platform {
		return nil, ErrNoAvailableAccount
	}
	var accounts []*ent.Account
	for _, a := range groupNode.AccountsForModel(model) {
		if a.Platform == platform {
			accounts = append(accounts, a)
		}
	}
	return accounts, nil
}

// checkSchedulability 先看状态（state + state_until），再叠加软约束（并发 / windowCost / RPM / session），取最严格者。
// model 用于推导请求所属的家族（gpt-image / chat 各算一个池），仅当该家族正在
// 冷却时才把账号当作 NotSchedulable —— 别的家族不受影响。
func (s *Scheduler) checkSchedulability(ctx context.Context, acc *ent.Account, model string, now time.Time) Schedulability {
	return s.checkSchedulabilityResult(ctx, acc, model, now, false, nil).normal
}

type schedulabilityResult struct {
	normal          Schedulability
	hardAffinity    Schedulability
	capacityBlocked bool
}

// checkHardAffinitySchedulability 用于 previous_response_id / continuation session 这类硬亲和。
// 它放宽滑动窗口费用和 degraded 兜底，让原续链账号有机会由上游确认。
// 已知本地冷却态不再探测原账号，交给上层恢复为换账号尝试。
// 不放宽 disabled / RPM / 并发 / session 等本地保护。
func (s *Scheduler) checkHardAffinitySchedulability(ctx context.Context, acc *ent.Account, model string, now time.Time) Schedulability {
	return s.checkSchedulabilityResult(ctx, acc, model, now, true, nil).hardAffinity
}

func (s *Scheduler) checkSchedulabilityResult(ctx context.Context, acc *ent.Account, model string, now time.Time, needHardAffinity bool, snapshot *selectionSnapshot) schedulabilityResult {
	if snapshot != nil && snapshot.err != nil {
		return schedulabilityResult{normal: NotSchedulable, hardAffinity: NotSchedulable}
	}
	acc = s.stateCache.Apply(acc)
	base := schedulabilityWithTransientAvoidance(acc, now)
	hardBase := base
	if needHardAffinity {
		hardBase = hardAffinitySchedulabilityWithTransientAvoidance(acc, now)
	}
	if base == NotSchedulable && (!needHardAffinity || hardBase == NotSchedulable) {
		return schedulabilityResult{normal: NotSchedulable, hardAffinity: NotSchedulable}
	}
	result := schedulabilityResult{normal: base, hardAffinity: hardBase}

	// 家族级冷却：撞过这个 family 的账号在冷却期内对该 family 不可调度，
	// 但对其它 family 仍可用。Redis 不可用时退化为不冷却，不阻断主链路。
	if family := ModelFamily(acc.Platform, model); family != "" && s.familyCooldown != nil {
		inCooldown, fromSnapshot := snapshot.inFamilyCooldown(acc.ID)
		if !fromSnapshot {
			_, inCooldown = s.familyCooldown.Until(ctx, acc.ID, family)
		}
		if inCooldown {
			result.normal = NotSchedulable
			result.hardAffinity = NotSchedulable
		}
		if result.normal == NotSchedulable && (!needHardAffinity || result.hardAffinity == NotSchedulable) {
			return result
		}
	}

	sched := s.concurrencySchedulability(ctx, acc, snapshot)
	if sched == NotSchedulable {
		result.capacityBlocked = true
	}
	if sched > result.normal {
		result.normal = sched
	}
	if sched > result.hardAffinity {
		result.hardAffinity = sched
	}
	if result.normal == NotSchedulable && (!needHardAffinity || result.hardAffinity == NotSchedulable) {
		return result
	}

	windowSched, fromSnapshot := snapshot.windowCostSchedulability(acc.ID)
	if !fromSnapshot {
		windowSched = s.windowCost.GetSchedulability(ctx, acc.ID, acc.Extra)
	}
	if windowSched > result.normal {
		result.normal = windowSched
		hardAffinitySched := windowSched
		if needHardAffinity && hardAffinitySched == NotSchedulable {
			hardAffinitySched = StickyOnly
		}
		if hardAffinitySched > result.hardAffinity {
			result.hardAffinity = hardAffinitySched
		}
	}
	if result.normal == NotSchedulable && (!needHardAffinity || result.hardAffinity == NotSchedulable) {
		return result
	}

	rpmSched, fromSnapshot := snapshot.rpmSchedulability(acc.ID)
	if !fromSnapshot {
		rpmSched = s.rpm.GetSchedulability(ctx, acc.ID, ExtraInt(acc.Extra, "max_rpm"))
	}
	if result.normal != NotSchedulable && rpmSched > result.normal {
		result.normal = rpmSched
	}
	if rpmSched > result.hardAffinity {
		result.hardAffinity = rpmSched
	}
	if result.normal == NotSchedulable && (!needHardAffinity || result.hardAffinity == NotSchedulable) {
		return result
	}

	sessionSched, fromSnapshot := snapshot.sessionSchedulability(acc.ID)
	if !fromSnapshot {
		sessionSched = s.session.GetSchedulability(ctx, acc.ID, acc.Extra)
	}
	if result.normal != NotSchedulable && sessionSched > result.normal {
		result.normal = sessionSched
	}
	if sessionSched > result.hardAffinity {
		result.hardAffinity = sessionSched
	}
	return result
}

func hardAffinityBaseSchedulability(acc *ent.Account, now time.Time) Schedulability {
	if acc == nil {
		return NotSchedulable
	}
	switch acc.State {
	case account.StateActive:
		return Normal
	case account.StateDisabled:
		return NotSchedulable
	case account.StateRateLimited:
		if acc.StateUntil != nil && acc.StateUntil.After(now) {
			return NotSchedulable
		}
		return Normal
	case account.StateDegraded:
		if acc.StateUntil != nil && acc.StateUntil.After(now) {
			return StickyOnly
		}
		return Normal
	default:
		return NotSchedulable
	}
}

// concurrencySchedulability 根据当前并发用量返回调度约束：
//
//	load >= 100% → NotSchedulable（调度器直接跳过，避免下游 acquireSlot 失败浪费 failover）
//	load >=  80% → StickyOnly（只有粘性会话能选中，新请求优先换账号）
//	否则         → Normal
//
// 存在 TOCTOU（这里看没满、下一瞬 acquireSlot 却满）：forwarder 会 failover 到下一个账号兜底。
func (s *Scheduler) concurrencySchedulability(ctx context.Context, acc *ent.Account, snapshot *selectionSnapshot) Schedulability {
	maxConc := acc.MaxConcurrency
	if maxConc <= 0 {
		maxConc = DefaultAccountMaxConcurrency
	}
	load := snapshot.currentLoad(s, ctx, acc.ID)
	if load >= maxConc {
		return NotSchedulable
	}
	if float64(load)/float64(maxConc) >= 0.8 {
		return StickyOnly
	}
	return Normal
}

// getCurrentLoad 读取 acquire/release 维护的账号并发 count key。
//
// count key 与 slot key 使用相同短 TTL；请求异常未 release 时，count 最晚随 TTL 过期。
func (s *Scheduler) getCurrentLoad(ctx context.Context, accountID int) int {
	if s.currentLoad != nil {
		return s.currentLoad(ctx, accountID)
	}
	if s.rdb == nil {
		return 0
	}
	counts := loadConcurrencyCounts(ctx, s.rdb, []int{accountID}, true)
	return counts[accountID]
}
