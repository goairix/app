package token

import (
	"encoding/json"
	"log"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pkg/errors"

	"github.com/goairix/app/internal/infrastructure/config"
)

const JwtAuthIdentifier = "dysodeng.com/dysodeng/app/auth"

// Token token 数据结构
type Token struct {
	Registered         bool       `json:"registered"` // 用户是否已注册
	Token              json.Token `json:"token"`
	Expire             int64      `json:"expire"`
	RefreshToken       json.Token `json:"refresh_token"`
	RefreshTokenExpire int64      `json:"refresh_token_expire"`
	Attach             any        `json:"attach,omitempty"`
}

// AuthCodeToken 核验码token数据结构
type AuthCodeToken struct {
	Token  json.Token
	Expire int64 `json:"expire"`
}

// GenerateToken 构建用户token
func GenerateToken(userType string, data map[string]any, attach map[string]any) (Token, error) {
	currentTime := time.Now().Unix()
	var tokenMethod *jwt.Token
	var refreshTokenMethod *jwt.Token
	var expire int64
	var refreshTokenExpire int64

	tokenClaims := jwt.MapClaims{
		"is_refresh_token": false,
		"token_type":       "biz", // 业务token
		"iss":              JwtAuthIdentifier,
		"aud":              JwtAuthIdentifier,
		"user_type":        userType,
	}
	refreshTokenClaims := jwt.MapClaims{
		"is_refresh_token": true,
		"token_type":       "biz", // 业务token
		"iss":              JwtAuthIdentifier,
		"aud":              JwtAuthIdentifier,
		"user_type":        userType,
	}

	switch userType {
	case "user": // 终端用户
		expire = 30 * 24 * 3600
		refreshTokenExpire = 2 * 30 * 24 * 3600

	case "ams": // 运营平台
		expire = 12 * 3600
		refreshTokenExpire = 24 * 3600

	default:
		return Token{}, errors.New("用户类型错误")
	}

	// biz payload
	for key, value := range data {
		tokenClaims[key] = value
		refreshTokenClaims[key] = value
	}

	// BizToken
	tokenClaims["iat"] = currentTime
	tokenClaims["exp"] = currentTime + expire
	tokenMethod = jwt.NewWithClaims(jwt.SigningMethodHS256, tokenClaims)

	// RefreshToken
	refreshTokenClaims["iat"] = currentTime
	refreshTokenClaims["exp"] = currentTime + refreshTokenExpire
	refreshTokenMethod = jwt.NewWithClaims(jwt.SigningMethodHS256, refreshTokenClaims)

	if tokenMethod == nil {
		log.Println("tokenMethod nil")
		return Token{}, errors.New("token生成错误")
	}
	if refreshTokenMethod == nil {
		log.Println("refreshTokenMethod nil")
		return Token{}, errors.New("token生成错误")
	}

	// token
	tokenSecret, err := signingKey()
	if err != nil {
		return Token{}, err
	}
	token, err := tokenMethod.SignedString(tokenSecret)
	if err != nil {
		return Token{}, errors.New("TOKEN生成错误")
	}

	// refreshToken
	refreshToken, err := refreshTokenMethod.SignedString(tokenSecret)
	if err != nil {
		return Token{}, errors.New("TOKEN生成错误")
	}

	t := Token{
		Registered:         true,
		Token:              token,
		Expire:             expire,
		RefreshToken:       refreshToken,
		RefreshTokenExpire: refreshTokenExpire,
	}

	if len(attach) > 0 {
		t.Attach = attach
	}

	return t, nil
}

// VerifyToken 验证用户token
func VerifyToken(token string) (map[string]any, error) {
	key, err := signingKey()
	if err != nil {
		return nil, err
	}
	jwtToken, err := jwt.Parse(
		token,
		func(_ *jwt.Token) (any, error) { return key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithJSONNumber(),
		jwt.WithExpirationRequired(),
	)
	if err != nil {
		log.Printf("%+v", err)
		errMsg := "token错误"
		if errors.Is(err, jwt.ErrTokenExpired) {
			errMsg = "token已过期"
		}
		return nil, errors.New(errMsg)
	}

	var ok bool
	var claims jwt.MapClaims
	if claims, ok = jwtToken.Claims.(jwt.MapClaims); ok && jwtToken.Valid {
		if claims["aud"] != JwtAuthIdentifier || claims["iss"] != JwtAuthIdentifier {
			return nil, errors.New("illegal token")
		}
		if claims["token_type"] != "biz" {
			return nil, errors.New("token类型错误")
		}
	} else {
		return nil, errors.New("illegal token")
	}

	return claims, nil
}

// signingKey 获取当前配置快照中的密钥，配置缺失时禁止签发和验证。
func signingKey() ([]byte, error) {
	cfg := config.Current()
	if cfg == nil || cfg.Security.JWT.Secret == "" {
		return nil, errors.New("JWT密钥未配置")
	}
	return []byte(cfg.Security.JWT.Secret), nil
}
