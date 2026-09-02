package auth

import (
	"Flowcron/internal/config"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Identity 表示从合法 JWT 中解析出的用户身份。
type Identity struct {
	UserID   uint64
	Username string
}

// Claims 是 FlowCron JWT 中保存的数据。
type Claims struct {
	UserID               uint64 `json:"user_id"`
	Username             string `json:"username"`
	jwt.RegisteredClaims        //匿名嵌入字段，JWT 库已经帮你定义好的标准 Claims
}

type TokenManager struct {
	secret         []byte
	issuer         string
	expireDuration time.Duration
}

func NewTokenManager(cfg *config.JWTConfig) *TokenManager {
	return &TokenManager{
		secret:         []byte(cfg.Secret),
		issuer:         cfg.Issuer,
		expireDuration: cfg.ExpireDuration(),
	}
}

func (m *TokenManager) Generate(userID uint64, username string) (string, time.Time, error) {
	now := time.Now()
	expiresAt := now.Add(m.expireDuration)
	claims := Claims{
		UserID:   userID,
		Username: username,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(expiresAt),
			Issuer:    m.issuer,
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodES256, claims)

	tokenString, err := token.SignedString(m.secret)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("签发 JWT 失败: %w", err)
	}
	return tokenString, expiresAt, nil
}

func (m *TokenManager) Verify(tokenString string) (*Identity, error) {
	if tokenString == "" {
		return nil, errors.New("JWT 不能为空")
	}
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(
		tokenString,
		claims,
		func(token *jwt.Token) (any, error) {
			// 明确要求使用 HMAC 签名，防止签名算法被替换。
			if token.Method != jwt.SigningMethodHS256 {
				return nil, fmt.Errorf(
					"不支持的 JWT 签名算法: %s",
					token.Method.Alg(),
				)
			}
			return m.secret, nil
		},
		jwt.WithValidMethods([]string{
			jwt.SigningMethodHS256.Alg(),
		}),
		jwt.WithIssuer(m.issuer),
	)
	if err != nil {
		return nil, fmt.Errorf("验证 JWT 失败: %w", err)
	}
	if !token.Valid {
		return nil, errors.New("JWT 无效")
	}
	if claims.UserID == 0 || claims.Username == "" {
		return nil, errors.New("JWT 用户身份不完整")
	}
	return &Identity{
		UserID:   claims.UserID,
		Username: claims.Username,
	}, nil
}
