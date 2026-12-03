package migration

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/goairix/app/internal/infrastructure/persistence/entity/user"
	"github.com/goairix/app/internal/infrastructure/pkg/db"
	"github.com/goairix/app/internal/infrastructure/pkg/model"
)

var userMigrations = []*gormigrate.Migration{
	{
		ID: "user_202510061500",
		Migrate: func(tx *gorm.DB) error {
			err := tx.AutoMigrate(&user.User{})
			if err != nil {
				return err
			}
			model.TableComment(tx, db.Driver(), (user.User{}).TableName(), "用户表")
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropTable(&user.User{})
		},
	},
}
