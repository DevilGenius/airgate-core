package account

import (
	"errors"

	"github.com/DevilGenius/airgate-core/internal/accountscope"
)

var (
	ErrInvalidSchedulingWeight = errors.New("调度权重必须是 0 到 1000000 之间的整数")
	// ErrAccountNotFound 账号不存在。
	ErrAccountNotFound = accountscope.ErrAccountNotFound
	// ErrStateWriterUnavailable 账号状态写入器不可用。
	ErrStateWriterUnavailable = errors.New("账号状态服务不可用")
	// ErrAccountEmailExists 账号邮箱已被未删除账号占用。
	ErrAccountEmailExists = errors.New("账号邮箱已存在")
	// ErrInvalidAccountEmail 账号邮箱格式非法。
	ErrInvalidAccountEmail = errors.New("账号邮箱格式无效")
	// ErrAccountEmailMismatch 顶层 email 与 credentials.email 不一致。
	ErrAccountEmailMismatch = errors.New("账号 email 与 credentials.email 不一致")
	// ErrPluginNotFound 未找到对应平台插件。
	ErrPluginNotFound = errors.New("未找到对应平台插件")
	// ErrUpstreamModels 仅向管理端公开模型查询失败及状态码，不转发上游错误正文。
	ErrUpstreamModels = errors.New("获取上游模型列表失败")
	// ErrModelRequired 缺少测试模型。
	ErrModelRequired = errors.New("请指定测试模型")
	// ErrTokenRefreshUnsupported 当前平台不支持令牌刷新。
	ErrTokenRefreshUnsupported = errors.New("该平台不支持刷新令牌")
	// ErrInvalidDateRange 日期范围参数非法。
	ErrInvalidDateRange = errors.New("日期范围无效")
	// ErrInvalidState 账号状态参数非法。
	ErrInvalidState = errors.New("账号状态无效")
	// ErrInvalidRateMultiplier 账号倍率非法。
	ErrInvalidRateMultiplier = errors.New("账号倍率必须是有限正数，范围为 0.01 到 100")
	// ErrInvalidModelDowngradeThreshold 模型成功率降级阈值必须在 0 到 1 之间。
	ErrInvalidModelDowngradeThreshold = errors.New("模型降级阈值必须是有限数值，范围为 0 到 1")
	// ErrConflictingPriorityUpdate 同时提交多个优先级更新模式。
	ErrConflictingPriorityUpdate = errors.New("固定优先级、优先级偏移和优先级序列只能设置一种")
	// ErrInvalidPriorityOffset 优先级偏移后的结果超出支持范围。
	ErrInvalidPriorityOffset = errors.New("优先级偏移后的结果必须在 -99999 到 99999 范围内")
	// ErrInvalidPrioritySequence 优先级序列配置非法或生成结果越界。
	ErrInvalidPrioritySequence = errors.New("优先级序列参数无效")
	// ErrInvalidModelPolicy 模型黑白名单策略非法。
	ErrInvalidModelPolicy = errors.New("模型策略无效")
	// ErrReauthRequired OAuth 凭证已失效，需要重新授权（refresh_token 失效且无法本地降级）。
	ErrReauthRequired = errors.New("账号凭证已失效，请重新授权")
)
