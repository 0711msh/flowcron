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
	ExistsByUsername(ctx context.Context, username string) (bool, error)
	Create(ctx context.Context, user *model.User) error
}

type UserService struct {
	repository UserRepository
}

func NewUserService(repository UserRepository) *UserService {
	return &UserService{
		repository: repository,
	}
}

type RegisterInput struct {
	Username string
	Password string
}

type RegisterOutput struct {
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
