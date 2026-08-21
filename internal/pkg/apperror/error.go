package apperror

import "net/http"

const (
	// CodeInvalidParams 表示请求参数不合法。
	CodeInvalidParams = 10001
	// CodeUsernameAlreadyExists 表示用户名已经存在。
	CodeUsernameAlreadyExists = 20001
	// CodeInternalError 表示服务内部错误。
	CodeInternalError = 50000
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
