package repository

import (
	"strings"

	"gorm.io/gorm"
)

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// escapeLikeValue 转义 LIKE 通配符，避免用户输入注入多余通配匹配。
func escapeLikeValue(value string) string {
	return likeEscaper.Replace(value)
}

// WhereLike 执行包含匹配查询，并转义用户输入中的通配符。
func WhereLike(tx *gorm.DB, field, value string) *gorm.DB {
	return tx.Where(field+" LIKE ?", "%"+escapeLikeValue(value)+"%")
}

// WhereRightLike 执行前缀匹配查询（可利用 B-Tree 索引），并转义通配符。
func WhereRightLike(tx *gorm.DB, field, value string) *gorm.DB {
	return tx.Where(field+" LIKE ?", escapeLikeValue(value)+"%")
}
