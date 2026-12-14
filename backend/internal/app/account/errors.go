package account

import (
	"errors"

	"github.com/DevilGenius/airgate-core/internal/accountscope"
)

var (
	// ErrAccountNotFound 账号不存在。
	ErrAccountNotFound = accountscope.ErrAccountNotFound
	// ErrStateWriterUnavailable 账号状态写入器不可用。
	ErrStateWriterUnavailable = errors.New("账号状态服务不可用")
	// ErrAccountEmailExists 账号邮箱已被未删除账号占用。
	ErrAccountEmailExists = errors.New("账号邮箱已存在")
	// ErrInvalidAccountType 不支持的账号类型。
	ErrInvalidAccountType = errors.New("不支持的账号类型")
	// ErrInvalidAccountEmail 账号邮箱格式非法。
	ErrInvalidAccountEmail = errors.New("账号邮箱格式无效")
	// ErrAccountEmailMismatch 顶层 email 与 credentials.email 不一致。
	ErrAccountEmailMismatch = errors.New("账号 email 与 credentials.email 不一致")
	// ErrPluginNotFound 未找到对应平台插件。
	ErrPluginNotFound = errors.New("未找到对应平台插件")
	// ErrUpstreamModels 仅向管理端公开模型查询失败及状态码，不转发上游错误正文。
	ErrUpstreamModels          = errors.New("获取上游模型列表失败")
	ErrUsageRefresh            = errors.New("用量刷新失败：未获取到有效的上游用量")
	ErrUsageRefreshing         = errors.New("用量正在刷新，请稍后重试")
	ErrUsageRefreshUnsupported = errors.New("该账号不支持刷新上游用量")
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
	// ErrInvalidModelPolicy 模型黑白名单策略非法。
	ErrInvalidModelPolicy = errors.New("模型策略无效")
	// ErrReauthRequired OAuth 凭证已失效，需要重新授权（refresh_token 失效且无法本地降级）。
	ErrReauthRequired = errors.New("账号凭证已失效，请重新授权")
)
