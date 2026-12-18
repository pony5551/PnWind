package validation

import (
	"errors"

	"github.com/go-playground/validator/v10"
)

// ErrorResponse 表示 ValidateStruct 返回的单字段校验错误项。
type ErrorResponse struct {
	FailedField string
	Tag         string
	Value       string
}

// ValidateStruct 校验结构体字段；复用包级并发安全的校验器实例，且对非结构体/nil 参数安全返回而不 panic。
func ValidateStruct(s any) []*ErrorResponse {
	var errs []*ErrorResponse
	if s == nil {
		return errs
	}
	err := std.validate.Struct(s)
	if err != nil {
		var validationErrs validator.ValidationErrors
		if errors.As(err, &validationErrs) {
			for _, fe := range validationErrs {
				errs = append(errs, &ErrorResponse{
					FailedField: fe.StructNamespace(),
					Tag:         fe.Tag(),
					Value:       fe.Param(),
				})
			}
		}
	}
	return errs
}
