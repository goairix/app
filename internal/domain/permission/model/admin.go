package model

import sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"

type Admin struct {
	ID           uint64
	Username     sharedVO.Username
	SafePassword sharedVO.Password
	RealName     string
	Telephone    sharedVO.Telephone
	Remark       string
	IsSuper      sharedVO.BinaryStatus // 是否为超级管理员。
	Status       sharedVO.BinaryStatus // 管理员账号是否启用。
}

func NewAdmin(
	username sharedVO.Username,
	password sharedVO.Password,
	realName string,
	telephone sharedVO.Telephone,
	remark string,
	status sharedVO.BinaryStatus,
) (*Admin, error) {
	return &Admin{
		Username:     username,
		SafePassword: password,
		RealName:     realName,
		Telephone:    telephone,
		Remark:       remark,
		IsSuper:      sharedVO.BinaryStatusFalse,
		Status:       status,
	}, nil
}
