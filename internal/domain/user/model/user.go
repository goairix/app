package model

import (
	"time"

	"github.com/google/uuid"

	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
	"github.com/goairix/app/internal/domain/user/errors"
	"github.com/goairix/app/internal/domain/user/valueobject"
)

// User 用户领域模型
type User struct {
	ID                  uuid.UUID
	Telephone           sharedVO.Telephone
	WxUnionID           valueobject.WxUnionID
	WxMiniProgramOpenID valueobject.WxMiniProgramOpenID
	WxOfficialOpenID    valueobject.WxOfficialOpenID
	Nickname            string
	Avatar              valueobject.Avatar
	Status              sharedVO.BinaryStatus // 用户账号是否启用。
	CreatedAt           time.Time
}

func NewUser(
	telephone sharedVO.Telephone,
	wxUnionID valueobject.WxUnionID,
	wxMiniProgramOpenID valueobject.WxMiniProgramOpenID,
	avatar valueobject.Avatar,
	nickname string,
) (*User, error) {
	id, _ := uuid.NewV7()
	u := &User{
		ID:                  id,
		Telephone:           telephone,
		WxUnionID:           wxUnionID,
		WxMiniProgramOpenID: wxMiniProgramOpenID,
		Nickname:            nickname,
		Avatar:              avatar,
		Status:              sharedVO.BinaryStatusTrue,
	}
	if err := u.Validate(); err != nil {
		return nil, err
	}
	return u, nil
}

func (u *User) Validate() error {
	if err := u.Telephone.Validate(); err != nil {
		return err
	}
	if err := u.WxUnionID.Validate(); err != nil {
		return err
	}
	if err := u.WxMiniProgramOpenID.Validate(); err != nil {
		return err
	}
	if err := u.Avatar.Validate(); err != nil {
		return err
	}
	return nil
}

// WeChatBindingForLogin 校验小程序身份并构造本次授权的绑定更新，空 UnionID 表示跳过该字段。
func (u User) WeChatBindingForLogin(openID, unionID string) (*User, error) {
	if openID == "" || u.WxMiniProgramOpenID.Value() != openID {
		return nil, errors.ErrUserTelephoneBound
	}
	id, err := valueobject.NewWxUnionID(unionID)
	if err != nil {
		return nil, err
	}
	u.WxUnionID = id
	return &u, nil
}
