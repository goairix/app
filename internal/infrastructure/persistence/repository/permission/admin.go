package permission

import (
	"context"

	"github.com/pkg/errors"
	"gorm.io/gorm"

	"github.com/goairix/app/internal/domain/permission/model"
	"github.com/goairix/app/internal/domain/permission/repository"
	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
	"github.com/goairix/app/internal/infrastructure/persistence/entity/permission"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

type adminRepository struct {
	baseTraceSpanName string
	txManager         transactions.TransactionManager
}

func NewAdminRepository(txManager transactions.TransactionManager) repository.AdminRepository {
	return &adminRepository{
		baseTraceSpanName: "infrastructure.persistence.repository.permission.AdminRepository",
		txManager:         txManager,
	}
}

func (repo *adminRepository) FindById(ctx context.Context, id uint64) (*model.Admin, error) {
	spanCtx, span := trace.Tracer().Start(ctx, repo.baseTraceSpanName+".FindById")
	defer span.End()

	tx := repo.txManager.GetTx(spanCtx)

	var info permission.Admin
	if err := tx.Where("id = ?", id).First(&info).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}

	return repo.adminFromModel(&info), nil
}

func (repo *adminRepository) FindByUsername(ctx context.Context, username sharedVO.Username) (*model.Admin, error) {
	spanCtx, span := trace.Tracer().Start(ctx, repo.baseTraceSpanName+".FindByUsername")
	defer span.End()

	tx := repo.txManager.GetTx(spanCtx)

	var info permission.Admin
	if err := tx.Where("username = ?", username.Value()).First(&info).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}

	return repo.adminFromModel(&info), nil
}

func (repo *adminRepository) ExistsByUsername(ctx context.Context, username sharedVO.Username) (bool, error) {
	spanCtx, span := trace.Tracer().Start(ctx, repo.baseTraceSpanName+".ExistsByUsername")
	defer span.End()

	tx := repo.txManager.GetTx(spanCtx)

	var info permission.Admin
	if err := tx.Where("username = ?", username.Value()).Select("id").First(&info).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
	}

	return info.ID > 0, nil
}

func (repo *adminRepository) Save(ctx context.Context, admin *model.Admin) error {
	tx := repo.txManager.GetTx(ctx)
	row := permission.Admin{
		Username:     admin.Username.Value(),
		SafePassword: admin.SafePassword.Value(),
		RealName:     admin.RealName,
		Telephone:    admin.Telephone.Value(),
		Remark:       admin.Remark,
		IsSuper:      admin.IsSuper.Uint(),
		Status:       admin.Status.Uint(),
	}
	if admin.ID == 0 {
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		admin.ID = row.ID
		return nil
	}

	// 显式写入零值以撤销权限；已有密码只由 ChangePassword 修改。
	row.ID = admin.ID
	result := tx.Model(&row).Select(
		"Username",
		"RealName",
		"Telephone",
		"Remark",
		"IsSuper",
		"Status",
		"UpdatedAt",
	).Updates(&row)
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}
	// MySQL 对相同内容的更新可能返回零行，需要区分记录缺失和重复保存。
	return tx.Select("id").First(&permission.Admin{}, admin.ID).Error
}

func (repo *adminRepository) ChangePassword(ctx context.Context, id uint64, password sharedVO.Password) error {
	spanCtx, span := trace.Tracer().Start(ctx, repo.baseTraceSpanName+".ChangePassword")
	defer span.End()
	tx := repo.txManager.GetTx(spanCtx).Model(&permission.Admin{})
	return tx.Where("id=?", id).Update("safe_password", password.Value()).Error
}

func (repo *adminRepository) adminFromModel(admin *permission.Admin) *model.Admin {
	username, _ := sharedVO.NewUsername(admin.Username)
	password, _ := sharedVO.NewPasswordByHashText(admin.SafePassword)
	telephone, _ := sharedVO.NewTelephone(admin.Telephone)
	return &model.Admin{
		ID:           admin.ID,
		Username:     username,
		SafePassword: password,
		RealName:     admin.RealName,
		Telephone:    telephone,
		Remark:       admin.Remark,
		IsSuper:      sharedVO.BinaryStatusByUint(admin.IsSuper),
		Status:       sharedVO.BinaryStatusByUint(admin.Status),
	}
}
