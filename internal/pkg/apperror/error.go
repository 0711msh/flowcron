package apperror

import "net/http"

const (
	// CodeInvalidParams 表示请求参数不合法。
	CodeInvalidParams = 10001
	// CodeUsernameAlreadyExists 表示用户名已经存在。
	CodeUsernameAlreadyExists = 20001
	// CodeInternalError 表示服务内部错误。
	CodeInternalError = 50000
	// CodeInvalidCredentials 表示用户名或密码错误。
	CodeInvalidCredentials = 20002
	// CodeUnauthorized 表示没有合法登录身份。
	CodeUnauthorized = 20003
	// CodeUserNotFound 表示用户不存在。
	CodeUserNotFound               = 20004
	CodeTaskStateConflict          = 30002
	CodeTaskInstanceNotFound       = 30003
	CodeWorkflowDefinitionNotFound = 30004
	CodeWorkflowVersionNotFound    = 30005

	CodeTaskNotFound = 30001
)

type AppError struct {
	HTTPStatus int
	Code       int
	Message    string
	Err        error
}

// Error 实现 Go 的 error 接口。
func (e *AppError) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

func (e *AppError) Unwrap() error {
	return e.Err
}

// InvalidParams 创建参数错误。
func InvalidParams(message string) *AppError {
	return &AppError{
		HTTPStatus: http.StatusBadRequest,
		Code:       CodeInvalidParams,
		Message:    message,
	}
}

// UsernameAlreadyExists 创建用户名重复错误。
func UsernameAlreadyExists() *AppError {
	return &AppError{
		HTTPStatus: http.StatusConflict,
		Code:       CodeUsernameAlreadyExists,
		Message:    "用户名已经存在",
	}
}

// Internal 创建服务内部错误。
//
// 返回给客户端的 Message 是固定的，不会泄漏底层错误信息。
// 真实错误保存在 Err 中，用于服务端日志。
func Internal(err error) *AppError {
	return &AppError{
		HTTPStatus: http.StatusInternalServerError,
		Code:       CodeInternalError,
		Message:    "服务内部错误",
		Err:        err,
	}
}

func InvalidCredentials() *AppError {
	return &AppError{
		HTTPStatus: http.StatusUnauthorized,
		Code:       CodeInvalidCredentials,
		Message:    "用户名或密码错误",
	}
}

// Unauthorized 创建未认证错误。
func Unauthorized() *AppError {
	return &AppError{
		HTTPStatus: http.StatusUnauthorized,
		Code:       CodeUnauthorized,
		Message:    "未登录或登录状态已失效",
	}
}

// UserNotFound 创建用户不存在错误。
func UserNotFound() *AppError {
	return &AppError{
		HTTPStatus: http.StatusNotFound,
		Code:       CodeUserNotFound,
		Message:    "用户不存在",
	}
}

func TaskNotFound() *AppError {
	return &AppError{
		HTTPStatus: http.StatusNotFound,
		Code:       CodeTaskNotFound,
		Message:    "任务不存在",
	}
}

// TaskStateConflict 表示任务当前状态不允许执行目标操作。
func TaskStateConflict(message string) *AppError {
	return &AppError{
		HTTPStatus: http.StatusConflict,
		Code:       CodeTaskStateConflict,
		Message:    message,
	}
}

func TaskInstanceNotFound() *AppError {
	return &AppError{
		HTTPStatus: http.StatusNotFound,
		Code:       CodeTaskInstanceNotFound,
		Message:    "任务实例不存在",
	}
}

// WorkflowDefinitionNotFound 表示工作流定义不存在或不属于当前用户。
func WorkflowDefinitionNotFound() *AppError {
	return &AppError{
		HTTPStatus: http.StatusNotFound,
		Code:       CodeWorkflowDefinitionNotFound,
		Message:    "工作流定义不存在",
	}
}

// WorkflowVersionNotFound 表示工作流版本不存在或不属于指定的工作流定义。
func WorkflowVersionNotFound() *AppError {
	return &AppError{
		HTTPStatus: http.StatusNotFound,
		Code:       CodeWorkflowVersionNotFound,
		Message:    "工作流版本不存在",
	}
}
