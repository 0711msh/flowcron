package service

import (
	"Flowcron/internal/model"
	"Flowcron/internal/pkg/apperror"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// usernamePattern 规定用户名只能包含字母、数字和下划线。
//
// 长度校验同时写在正则中：3 到 32 个字符。
var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{3,32}$`)

type UserRepository interface {
	ExistsByUsername(
		ctx context.Context,
		username string,
	) (bool, error)

	Create(
		ctx context.Context,
		user *model.User,
	) error

	FindByUsername(
		ctx context.Context,
		username string,
	) (*model.User, error)

	FindByID(
		ctx context.Context,
		userID uint64,
	) (*model.User, error)
}

type TokenIssuer interface {
	Generate(userID uint64, username string) (string, time.Time, error)
}

type UserService struct {
	repository  UserRepository
	tokenIssuer TokenIssuer
}

func NewUserService(repository UserRepository, tokenIssuer TokenIssuer) *UserService {
	return &UserService{
		repository:  repository,
		tokenIssuer: tokenIssuer,
	}
}

type RegisterInput struct {
	Username string
	Password string
}

type LoginInput struct {
	Username string
	Password string
}

type LoginOutput struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type RegisterOutput struct {
	ID        uint64    `json:"id"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
}

// 这个专门给：GET /profile这种查询用户资料的接口使用。
type UserProfile struct {
	ID        uint64    `json:"id"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *UserService) Register(ctx context.Context, input RegisterInput) (*RegisterOutput, error) {
	username := strings.TrimSpace(input.Username)
	if !usernamePattern.MatchString(username) {
		return nil, apperror.InvalidParams(
			"用户名必须为 3 到 32 位，只能包含字母、数字和下划线",
		)
	}
	if len(input.Password) < 8 || len(input.Password) > 72 {
		return nil, apperror.InvalidParams(
			"密码长度必须为 8 到 72 字节",
		)
	}
	exists, err := s.repository.ExistsByUsername(ctx, username)
	if err != nil {
		return nil, apperror.Internal(
			fmt.Errorf("检查用户名失败: %w", err),
		)
	}
	if exists {
		return nil, apperror.UsernameAlreadyExists()
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, apperror.Internal(
			fmt.Errorf("生成密码哈希失败: %w", err),
		)
	}
	user := &model.User{
		Username:     username,
		PasswordHash: string(passwordHash),
	}
	if err := s.repository.Create(ctx, user); err != nil {
		// 即使已经提前查询用户名是否存在，
		// 两个并发请求仍可能同时通过检查。
		//
		// 数据库唯一索引是最终保障。
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, apperror.UsernameAlreadyExists()
		}
		return nil, apperror.Internal(
			fmt.Errorf("保存用户失败: %w", err),
		)
	}
	return &RegisterOutput{
		ID:        user.ID,
		Username:  user.Username,
		CreatedAt: user.CreatedAt,
	}, nil

}

func (s *UserService) Login(ctx context.Context, input LoginInput) (*LoginOutput, error) {
	username := strings.TrimSpace(input.Username)
	if username == "" || input.Password == "" {
		return nil, apperror.InvalidParams(
			"用户名和密码不能为空",
		)
	}
	user, err := s.repository.FindByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.InvalidCredentials()
		}
		return nil, apperror.Internal(
			fmt.Errorf("查询登录用户失败: %w", err),
		)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(input.Password)); err != nil {
		return nil, apperror.InvalidCredentials()
	}
	if s.tokenIssuer == nil {
		return nil, apperror.Internal(
			errors.New("TokenIssuer 未配置"),
		)
	}
	token, expiresAt, err := s.tokenIssuer.Generate(
		user.ID,
		user.Username,
	)
	if err != nil {
		return nil, apperror.Internal(
			fmt.Errorf("签发登录令牌失败: %w", err),
		)
	}
	return &LoginOutput{
		AccessToken: token,
		TokenType:   "Bearer",
		ExpiresAt:   expiresAt,
	}, nil
}

func (s *UserService) GetProFile(
	ctx context.Context,
	userID uint64,
) (*UserProfile, error) {

	if userID == 0 {
		return nil, apperror.Unauthorized()
	}

	user, err := s.repository.FindByID(ctx, userID)
	if err != nil {

		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperror.UserNotFound()
		}

		return nil, apperror.Internal(
			fmt.Errorf("查询用户资料失败: %w", err),
		)
	}

	return &UserProfile{
		ID:        user.ID,
		Username:  user.Username,
		CreatedAt: user.CreatedAt,
	}, nil
}
