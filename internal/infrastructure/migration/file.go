package migration

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/goairix/app/internal/infrastructure/persistence/entity/file"
	"github.com/goairix/app/internal/infrastructure/pkg/model"
)

var fileMigrations = []*gormigrate.Migration{
	{
		ID: "file_202510041830",
		Migrate: func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&file.File{}, &file.MultipartUpload{}); err != nil {
				return err
			}
			model.TableComment(
				tx,
				tx.Name(),
				(file.File{}).TableName(),
				"文件记录表",
			)
			model.TableComment(
				tx,
				tx.Name(),
				(file.MultipartUpload{}).TableName(),
				"文件分片上传记录表",
			)
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropTable(&file.File{}, &file.MultipartUpload{})
		},
	},
	{
		ID: "file_202612060100",
		Migrate: func(tx *gorm.DB) error {
			m := tx.Migrator()
			row := &file.MultipartUpload{}
			if !m.HasColumn(row, "ExpiresAt") {
				if err := m.AddColumn(row, "ExpiresAt"); err != nil {
					return err
				}
			}
			if !m.HasIndex(row, "file_mu_expiry_idx") {
				return m.CreateIndex(row, "file_mu_expiry_idx")
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			m := tx.Migrator()
			row := &file.MultipartUpload{}
			if err := m.DropIndex(row, "file_mu_expiry_idx"); err != nil {
				return err
			}
			return m.DropColumn(row, "ExpiresAt")
		},
	},
	{
		ID: "file_202612120100",
		Migrate: func(tx *gorm.DB) error {
			m := tx.Migrator()
			// 为存量表同步扩宽 ext(varchar(20)) 与 mime_type(varchar(100))，避免长 MIME 类型（如 docx/xlsx）写入失败。
			for _, dst := range []any{&file.File{}, &file.MultipartUpload{}} {
				if !m.HasTable(dst) {
					continue
				}
				if m.HasColumn(dst, "Ext") {
					if err := m.AlterColumn(dst, "Ext"); err != nil {
						return err
					}
				}
				if m.HasColumn(dst, "MimeType") {
					if err := m.AlterColumn(dst, "MimeType"); err != nil {
						return err
					}
				}
			}
			if err := tx.AutoMigrate(&file.DirectUpload{}); err != nil {
				return err
			}
			model.TableComment(
				tx,
				tx.Name(),
				(file.DirectUpload{}).TableName(),
				"文件客户端直传会话表",
			)
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropTable(&file.DirectUpload{})
		},
	},
}
