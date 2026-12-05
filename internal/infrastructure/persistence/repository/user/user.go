package user

import (
	"context"

	"github.com/google/uuid"
	"github.com/pkg/errors"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	passportVO "github.com/goairix/app/internal/domain/passport/valueobject"
	sharedVO "github.com/goairix/app/internal/domain/shared/valueobject"
	userErrors "github.com/goairix/app/internal/domain/user/errors"
	"github.com/goairix/app/internal/domain/user/model"
	"github.com/goairix/app/internal/domain/user/repository"
	"github.com/goairix/app/internal/domain/user/valueobject"
	userAdapter "github.com/goairix/app/internal/infrastructure/adapter/user"
	"github.com/goairix/app/internal/infrastructure/persistence/entity/user"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	sharedModel "github.com/goairix/app/internal/infrastructure/pkg/model"
	"github.com/goairix/app/internal/infrastructure/pkg/telemetry/trace"
)

// AccountStatusReader queries account status for token verification with the startup transaction manager.
type AccountStatusReader struct {
	txManager transactions.TransactionManager
}

// NewAccountStatusReader only needs SQL to check the current persisted status.
func NewAccountStatusReader(txManager transactions.TransactionManager) *AccountStatusReader {
	return &AccountStatusReader{txManager: txManager}
}

type userRepository struct {
	*AccountStatusReader
	baseTraceSpanName string
	avatarPaths       *userAdapter.AvatarPaths
}

func NewUserRepository(
	txManager transactions.TransactionManager,
	avatarPaths *userAdapter.AvatarPaths,
) repository.UserRepository {
	return &userRepository{
		baseTraceSpanName:   "infrastructure.persistence.repository.user.UserRepository",
		AccountStatusReader: NewAccountStatusReader(txManager),
		avatarPaths:         avatarPaths,
	}
}

func (repo *userRepository) FindById(ctx context.Context, id uuid.UUID) (*model.User, error) {
	spanCtx, span := trace.Tracer().Start(ctx, repo.baseTraceSpanName+".FindById")
	defer span.End()

	tx := repo.txManager.GetTx(spanCtx)

	var info user.User
	if err := tx.Where("id = ?", id).First(&info).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}

	return repo.userFromModel(&info), nil
}

func (repo *userRepository) FindByTelephone(ctx context.Context, telephone string) (*model.User, error) {
	spanCtx, span := trace.Tracer().Start(ctx, repo.baseTraceSpanName+".FindByTelephone")
	defer span.End()

	tx := repo.txManager.GetTx(spanCtx)

	var info user.User
	if err := tx.Where("telephone = ?", telephone).First(&info).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}

	return repo.userFromModel(&info), nil
}

func (repo *userRepository) FindByUnionId(ctx context.Context, unionId string) (*model.User, error) {
	spanCtx, span := trace.Tracer().Start(ctx, repo.baseTraceSpanName+".FindByUnionId")
	defer span.End()

	tx := repo.txManager.GetTx(spanCtx)

	var info user.User
	if err := tx.Where("wx_union_id = ?", unionId).First(&info).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}

	return repo.userFromModel(&info), nil
}

func (repo *userRepository) FindByOpenId(ctx context.Context, platform, openId string) (*model.User, error) {
	spanCtx, span := trace.Tracer().Start(ctx, repo.baseTraceSpanName+".FindByOpenId")
	defer span.End()

	tx := repo.txManager.GetTx(spanCtx)

	if platform == passportVO.PlatformWxMinioProgram.String() {
		tx = tx.Where("wx_mini_program_openid = ?", openId)
	} else {
		tx = tx.Where("wx_official_openid = ?", openId)
	}

	var info user.User
	if err := tx.First(&info).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}

	return repo.userFromModel(&info), nil
}

// Create 插入新用户，重复主键和唯一键冲突交由数据库拒绝。
func (repo *userRepository) Create(ctx context.Context, u *model.User) error {
	spanCtx, span := trace.Tracer().Start(ctx, repo.baseTraceSpanName+".Create")
	defer span.End()

	row := repo.toModel(spanCtx, u)
	if err := repo.txManager.GetTx(spanCtx).Create(row).Error; err != nil {
		return err
	}
	u.ID, u.CreatedAt = row.ID, row.CreatedAt.Time
	return nil
}

// UpdateWeChatBinding 在同一行锁下校验当前绑定和账号状态，避免旧资料覆盖并发变更。
func (repo *userRepository) UpdateWeChatBinding(ctx context.Context, u *model.User) error {
	spanCtx, span := trace.Tracer().Start(ctx, repo.baseTraceSpanName+".UpdateWeChatBinding")
	defer span.End()

	return repo.txManager.Transaction(spanCtx, func(txCtx context.Context) error {
		tx := repo.txManager.GetTx(txCtx)
		var row user.User
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, "id = ?", u.ID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return userErrors.ErrUserNotFound
		}
		if err != nil {
			return err
		}
		if row.Status == 0 {
			return userErrors.ErrUserDisabled
		}
		if row.Telephone != u.Telephone.Value() {
			return userErrors.ErrUserTelephoneBound
		}
		binding, err := repo.userFromModel(&row).
			WeChatBindingForLogin(u.WxMiniProgramOpenID.Value(), u.WxUnionID.Value())
		if err != nil {
			return err
		}
		// 微信未返回 UnionID 时保留已有绑定。
		unionID := binding.WxUnionID.Value()
		if unionID == "" || unionID == row.WxUnionID {
			return nil
		}
		result := tx.Model(&row).Update("wx_union_id", unionID)
		if result.Error == nil && result.RowsAffected != 1 {
			return errors.New("微信绑定未写入")
		}
		return result.Error
	})
}

// ChangeStatus 允许显式写入零，重复设置同一状态也视为成功。
func (repo *userRepository) ChangeStatus(ctx context.Context, id uuid.UUID, status sharedVO.BinaryStatus) error {
	spanCtx, span := trace.Tracer().Start(ctx, repo.baseTraceSpanName+".ChangeStatus")
	defer span.End()

	tx := repo.txManager.GetTx(spanCtx)
	result := tx.Model(&user.User{}).
		Where("id = ?", id).
		Update("status", sharedVO.BinaryStatusByBool(status.Bool()).Uint())
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}
	// MySQL 对重复设置相同值的更新可能返回零行，确认账号仍存在。
	enabled, err := repo.IsEnabled(spanCtx, id)
	if err == nil && enabled != status.Bool() {
		return errors.New("用户状态未写入")
	}
	return err
}

// IsEnabled 只读账号状态，并兼容历史记录中用于表示启用的非零值。
func (repo *AccountStatusReader) IsEnabled(ctx context.Context, id uuid.UUID) (bool, error) {
	spanCtx, span := trace.Tracer().Start(
		ctx,
		"infrastructure.persistence.repository.user.UserRepository.IsEnabled",
	)
	defer span.End()

	var row user.User
	err := repo.txManager.GetTx(spanCtx).Select("status").Take(&row, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, userErrors.ErrUserNotFound
	}
	return row.Status != 0, err
}

func (repo *userRepository) userFromModel(u *user.User) *model.User {
	telephone, _ := sharedVO.NewTelephone(u.Telephone)
	wxUnionId, _ := valueobject.NewWxUnionID(u.WxUnionID)
	wxMiniProgramOpenId, _ := valueobject.NewWxMiniProgramOpenID(u.WxMiniProgramOpenID)
	wxOfficialOpenId, _ := valueobject.NewWxOfficialOpenID(u.WxOfficialOpenID)
	avatar, _ := valueobject.NewAvatar(u.Avatar)
	return &model.User{
		ID:                  u.ID,
		Telephone:           telephone,
		WxUnionID:           wxUnionId,
		WxMiniProgramOpenID: wxMiniProgramOpenId,
		WxOfficialOpenID:    wxOfficialOpenId,
		Nickname:            u.Nickname,
		Avatar:              avatar,
		Status:              sharedVO.BinaryStatusByUint(u.Status),
		CreatedAt:           u.CreatedAt.Time,
	}
}

func (repo *userRepository) toModel(ctx context.Context, u *model.User) *user.User {
	return &user.User{
		DistributedPrimaryKeyID: sharedModel.DistributedPrimaryKeyID{ID: u.ID},
		Telephone:               u.Telephone.String(),
		WxUnionID:               u.WxUnionID.String(),
		WxMiniProgramOpenID:     u.WxMiniProgramOpenID.String(),
		WxOfficialOpenID:        u.WxOfficialOpenID.String(),
		Nickname:                u.Nickname,
		Avatar:                  repo.avatarPaths.StoragePath(ctx, u.Avatar),
		Status:                  u.Status.Uint(),
	}
}
