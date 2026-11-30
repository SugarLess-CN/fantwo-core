// Package errcode 业务错误码体系（i18n + 独立业务码契约，2026-11-24 定稿）。
//
// 响应契约：
//
//	{"message":"Article not found","status_code":40401}
//
// status_code 是【自定义业务错误码】，与 HTTP 状态码无关：
//   - 0 = 成功（所有成功响应默认值）
//   - 5 位 = 通用/无域前缀错误（10000~19999）
//   - 6 位 = 带域前缀：2 认证用户 / 3 内容 / 4 交易 / 5 运营 / 6 基础设施 / 7 RBAC
//   - HTTP 状态码仍然标准（404/401/403...），供网关/浏览器/监控使用
//
// Err 结构：
//   - BizCode 对外 status_code（5~6 位业务码）
//   - Key + Args 走 i18n 文案表（不持文案）
//   - RawMsg 是 With/Withf 的英文覆盖出口
package errcode

import (
	"fmt"
	"net/http"

	"github.com/SugarLess-CN/fantwo-core/internal/pkg/i18n"
)

// 业务错误码段位（5~6 位）。
const (
	BizOK          = 0     // 成功（默认）
	BizGenericBase = 10000 // 通用错误段起点
	BizAuthBase    = 20000 // 认证与用户域
	BizContentBase = 30000 // 内容域
	BizTradeBase   = 40000 // 交易域
	BizOpsBase     = 50000 // 运营域
	BizInfraBase   = 60000 // 基础设施域
	BizRBACBase    = 70000 // RBAC
)

// 通用错误码（5 位，10000 段）。
const (
	BizBadRequest      = 10001
	BizUnauthorized    = 10002
	BizForbidden       = 10003
	BizNotFound        = 10004
	BizConflict        = 10005
	BizTooManyRequests = 10006
	BizInternal        = 10007
	BizInvalidParam    = 10008
	BizDependencyDown  = 10009
	BizResourceInUse   = 10010
	BizExpired         = 10011
	BizNotAllow        = 10012
	BizRewardClaimed   = 10013
	BizOperationFailed = 10014
	BizAlreadyExists   = 10015
)

// Err 业务错误描述。
type Err struct {
	BizCode int // 对外 status_code（5~6 位业务码，与 HTTP 无关）
	HTTP    int // HTTP 状态码（404/401/403...，供网关与监控）
	Key     i18n.Key
	Args    []interface{}
	// RawMsg 非空时优先于 Key（With/Withf 覆盖的场景，含动态业务数据）。
	RawMsg string
}

// Error 实现 error 接口（供日志使用，取英文文案）。
//
// 注意：这里刻意用 MsgText() 而不是 Msg() —— 日志要人能读，前端要 key。
func (e *Err) Error() string { return e.MsgText() }

// Msg 对外响应里的 message 字段值。
//
// **返回 i18n key 本身，不返回翻译后的文案**（用户 2026-11-27 指定）：
//   - 后端只负责给 key，翻译由前端按自己的语言包处理；
//   - 好处：后端加文案不用改前端，前端换语言不用改后端；响应体也更小。
//
// 例外：RawMsg 非空时原样返回（动态业务数据，如「8.0MB > 7MB」这类含实测值的提示，
// 翻不动，也不该翻）。
func (e *Err) Msg() string {
	if e == nil {
		return string(i18n.CommonInternal)
	}
	if e.RawMsg != "" {
		return e.RawMsg
	}
	if e.Key != "" {
		// 带参数时仍需格式化（参数是业务数据），但文案骨架仍是 key 形式：
		// 前端拿到 key 后自行替换占位符，这里把参数一并保留在 Args 里。
		return string(e.Key)
	}
	return string(i18n.CommonInternal)
}

// MsgArgs 占位符实参（i18n 的 message_args 字段来源），只含可安全外传的标量。
//
// 为什么需要它：2026-11-27 起 message 只返回 key（如 `upload.file_too_large`），
// 而 `docs/27` 里有 40 个 key 带 `%s` / `%d` / `%.1f` 占位符。前端拿到 key
// 却不知道 `%s` 是什么，只能把占位符抹掉（实测前端就是这么兜的：
// 「文件过大」而不是「8.0MB > 7MB」）。本方法把这些实参按**占位符出现顺序**
// 交给前端，前端用 `message_args[0]`、`[1]` 填自己的本地化模板。
//
// 三条硬约束：
//  1. **顺序即语义**：切片下标对应 i18n 文案里第 N 个占位符，不做键值映射
//     （键值映射要求 call site 记住命名，本项目 67 处 WithKeyf 全是位置参数）。
//  2. **只放标量**：string / 各类整数 / float / bool / nil 原样；其它类型
//     （error、struct、指针、map、切片）统一 `fmt.Sprint` 降级成字符串 ——
//     message_args 会进响应体，不能把内部结构泄漏出去（docs/19 §一之二 ⑧）。
//  3. **RawMsg 优先时返回 nil**：With/Withf 用 RawMsg 覆盖文案的场景
//     （含实测业务数据的动态字符串），前端本来就能直接展示 RawMsg，
//     再给一份 args 属于重复表达。
//
// 向后兼容：Args 为空（绝大多数错误码）时返回 nil，response 层据此整个字段省略，
// 老客户端的响应体一个字节都不变。
func (e *Err) MsgArgs() []interface{} {
	if e == nil || len(e.Args) == 0 {
		return nil
	}
	if e.RawMsg != "" {
		// RawMsg 已经把实参格式化进文案了（Withf），前端直接展示 RawMsg 即可。
		return nil
	}
	out := make([]interface{}, 0, len(e.Args))
	for _, a := range e.Args {
		out = append(out, SafeArg(a))
	}
	return out
}

// SafeArg 把单个占位符实参收敛成可安全进 JSON 的形态。
//
// 导出原因：`internal/pkg/response` 的 SuccessMsg 也要做同一件事
// （成功提示的 message 同样是 key + message_args 形态）。两处写两遍会漂移，
// 所以判据只留这一份，两边都调它。
//
// 规则：标量（string / 整数 / 浮点 / bool / nil）原样；其它类型（error、
// struct、指针、map、切片）统一 `fmt.Sprint` 降级 —— message_args 进响应体，
// 不能把内部结构泄漏出去（docs/19 §一之二 ⑧）。
func SafeArg(a interface{}) interface{} {
	if isSafeArg(a) {
		return a
	}
	return fmt.Sprint(a)
}

// isSafeArg 判断实参能否原样进 JSON（标量与 nil）。
//
// 不用 reflect：这里只需要区分「JSON 天然支持的类型」与「其它」，
// 类型断言比反射快且读起来直观；未命中即降级成字符串。
func isSafeArg(a interface{}) bool {
	switch a.(type) {
	case nil, string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64:
		return true
	}
	return false
}

// MsgText 翻译后的英文文案（仅后端日志、监控、Error() 使用，不进响应体）。
//
// 优先级：RawMsg > i18n 文案（带参数格式化）> key 原样返回（漏配时）。
func (e *Err) MsgText() string {
	if e == nil {
		return i18n.T(i18n.CommonInternal)
	}
	if e.RawMsg != "" {
		return e.RawMsg
	}
	if e.Key != "" {
		return i18n.Tf(e.Key, e.Args...)
	}
	return i18n.T(i18n.CommonInternal)
}

// StatusCode 对外暴露的 status_code（= BizCode，业务错误码）。
func (e *Err) StatusCode() int {
	if e == nil {
		return BizInternal
	}
	return e.BizCode
}

// 预定义错误码。
//
// 注意：只声明 Key 与 BizCode，不声明文案 —— 文案在 i18n/en.go，全英文。
var (
	// Success 成功（status_code=0）。
	Success = &Err{BizCode: BizOK, HTTP: http.StatusOK, Key: i18n.CommonOK}

	// ErrBadRequest 参数错误（400 / 10001）。
	ErrBadRequest = &Err{BizCode: BizBadRequest, HTTP: http.StatusBadRequest, Key: i18n.CommonBadRequest}
	// ErrUnauthorized 未登录 / token 失效（401 / 10002）。
	ErrUnauthorized = &Err{BizCode: BizUnauthorized, HTTP: http.StatusUnauthorized, Key: i18n.CommonUnauthorized}
	// ErrForbidden 无权限（403 / 10003）。
	ErrForbidden = &Err{BizCode: BizForbidden, HTTP: http.StatusForbidden, Key: i18n.CommonForbidden}
	// ErrNotFound 资源不存在（404 / 10004）。
	ErrNotFound = &Err{BizCode: BizNotFound, HTTP: http.StatusNotFound, Key: i18n.CommonNotFound}
	// ErrMethodNotAllowed 方法不允许（405 / 10004）。
	ErrMethodNotAllowed = &Err{BizCode: BizNotFound, HTTP: http.StatusMethodNotAllowed, Key: i18n.CommonMethodNotAllowed}
	// ErrConflict 资源冲突（409 / 10005）。
	ErrConflict = &Err{BizCode: BizConflict, HTTP: http.StatusConflict, Key: i18n.CommonConflict}
	// ErrTooManyRequests 限流（429 / 10006）。
	ErrTooManyRequests = &Err{BizCode: BizTooManyRequests, HTTP: http.StatusTooManyRequests, Key: i18n.CommonTooManyRequests}
	// ErrInternal 服务内部错误（500 / 10007）。
	ErrInternal = &Err{BizCode: BizInternal, HTTP: http.StatusInternalServerError, Key: i18n.CommonInternal}
	// ErrInvalidParam 参数格式错误（400 / 10008）。
	ErrInvalidParam = &Err{BizCode: BizInvalidParam, HTTP: http.StatusBadRequest, Key: i18n.CommonInvalidParameter}
	// ErrDependencyUnavailable 依赖服务不可用（503 / 10009）。
	ErrDependencyUnavailable = &Err{BizCode: BizDependencyDown, HTTP: http.StatusServiceUnavailable, Key: i18n.CommonDependencyUnavailable}
	// ErrResourceInUse 资源仍被引用（409 / 10010）。
	ErrResourceInUse = &Err{BizCode: BizResourceInUse, HTTP: http.StatusConflict, Key: i18n.CommonResourceInUse}
	// ErrExpired 已过期（410 / 10011）。
	ErrExpired = &Err{BizCode: BizExpired, HTTP: http.StatusGone, Key: i18n.CommonExpired}
	// ErrNotAllow 不允许的操作（403 / 10012）。
	ErrNotAllow = &Err{BizCode: BizNotAllow, HTTP: http.StatusForbidden, Key: i18n.CommonNotAllowed}
	// ErrRewardClaimed 奖励已领取（409 / 10013）。
	ErrRewardClaimed = &Err{BizCode: BizRewardClaimed, HTTP: http.StatusConflict, Key: i18n.CommonRewardAlreadyClaimed}
	// ErrOperationFailed 操作失败（500 / 10014）。
	ErrOperationFailed = &Err{BizCode: BizOperationFailed, HTTP: http.StatusInternalServerError, Key: i18n.CommonOperationFailed}
	// ErrAlreadyExists 已存在（409 / 10015）。
	ErrAlreadyExists = &Err{BizCode: BizAlreadyExists, HTTP: http.StatusConflict, Key: i18n.CommonAlreadyExists}
)

// 基础设施域业务码（60000 段）。
const (
	BizInfraUnavailable = 60001
	BizSearchInit       = 60002
)

// With 用一段自定义英文提示覆盖（用于需要拼接业务数据的场景）。
//
// 优先推荐 WithKeyf；With 留给确实无法预置文案的少数情况。
func (e *Err) With(msg string) *Err {
	if e == nil {
		e = ErrInternal
	}
	return &Err{BizCode: e.BizCode, HTTP: e.HTTP, RawMsg: msg}
}

// Withf 格式化覆盖。
//
// 保留原 Key（若有）：message 返回 key 的模式下，前端按 key 匹配；
// RawMsg 含动态业务数据（如「8.0MB > 7MB」），日志/MsgText 用，前端不用。
func (e *Err) Withf(format string, args ...interface{}) *Err {
	msg := fmt.Sprintf(format, args...)
	if e == nil {
		return &Err{RawMsg: msg}
	}
	return &Err{BizCode: e.BizCode, HTTP: e.HTTP, Key: e.Key, RawMsg: msg}
}

// WithKey 换成另一个 i18n key（保留原 BizCode/HTTP）。
func (e *Err) WithKey(k i18n.Key) *Err {
	if e == nil {
		e = ErrInternal
	}
	return &Err{BizCode: e.BizCode, HTTP: e.HTTP, Key: k}
}

// WithKeyf 换成 i18n key + 参数。
func (e *Err) WithKeyf(k i18n.Key, args ...interface{}) *Err {
	if e == nil {
		e = ErrInternal
	}
	return &Err{BizCode: e.BizCode, HTTP: e.HTTP, Key: k, Args: args}
}

// WithBizCode 覆盖业务码（域专属细分码场景）。
func (e *Err) WithBizCode(code int) *Err {
	if e == nil {
		e = ErrInternal
	}
	return &Err{BizCode: code, HTTP: e.HTTP, Key: e.Key, Args: e.Args, RawMsg: e.RawMsg}
}
