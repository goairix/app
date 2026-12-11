package valueobject

import (
	"github.com/goairix/app/internal/domain/shared/errors"
)

// Username 用户名值对象
type Username struct {
	value string
}

func NewUsername(value string) (Username, error) {
	u := Username{
		value: value,
	}
	if err := u.Validate(); err != nil {
		return Username{}, err
	}
	return u, nil
}

func (u Username) Validate() error {
	if u.value == "" {
		return errors.ErrSharedUsernameEmpty
	}
	if len(u.value) < 5 || len(u.value) > 50 {
		return errors.ErrSharedUsernameLengthMismatch
	}
	for i := 0; i < len(u.value); i++ {
		c := u.value[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isLetter && !isDigit && c != '_' {
			return errors.ErrSharedUsernameInvalid
		}
	}
	return nil
}

// Value 获取用户名值
func (u Username) Value() string {
	return u.value
}
