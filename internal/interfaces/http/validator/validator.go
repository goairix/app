package validator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/locales/zh"
	translator "github.com/go-playground/universal-translator"
	"github.com/go-playground/validator/v10"

	"github.com/goairix/app/internal/interfaces/http/dto/response/api"
)

var (
	trans translator.Translator
)

// InitValidator 初始化验证器
func InitValidator() {
	if v, ok := binding.Validator.Engine().(*validator.Validate); ok {
		zhTrans := zh.New()
		uni := translator.New(zhTrans, zhTrans)
		trans, _ = uni.GetTranslator("zh")

		// 注册一个函数，获取 struct tag 中的 msg 标签作为错误提示信息
		v.RegisterTagNameFunc(func(fld reflect.StructField) string {
			msg := fld.Tag.Get("msg")
			if msg == "" {
				msg = fld.Tag.Get("json")
			}
			return msg
		})
	}
}

// BindJSON 绑定并校验 JSON 请求体；遇到 MaxBytesError 时统一返回 HTTP 413 JSON 响应。
func BindJSON(ctx *gin.Context, spanCtx context.Context, dst any) bool {
	if err := ctx.ShouldBindJSON(dst); err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			ctx.JSON(http.StatusRequestEntityTooLarge, api.Fail(spanCtx, "请求体过大", api.CodeFail))
			return false
		}
		ctx.JSON(http.StatusOK, api.Fail(spanCtx, TransError(err), api.CodeFail))
		return false
	}
	return true
}

// TransError 翻译错误信息
func TransError(err error) string {
	var validationErrors validator.ValidationErrors
	if errors.As(err, &validationErrors) && len(validationErrors) > 0 {
		e := validationErrors[0]
		if e.Tag() == "max" && e.Param() != "" {
			return fmt.Sprintf("参数数量超出最大限制(%s)", e.Param())
		}
		return e.Field()
	}
	return err.Error()
}

// Translator 获取验证器
func Translator() translator.Translator {
	return trans
}
