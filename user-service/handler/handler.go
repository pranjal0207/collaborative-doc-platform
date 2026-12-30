package handler

import (
	"context"
	"errors"
	"time"

	"golang.org/x/crypto/bcrypt"

	"pranjal0207/collaborative-doc-platform/user-service/auth"
	"pranjal0207/collaborative-doc-platform/user-service/model"
	pb "pranjal0207/collaborative-doc-platform/user-service/proto"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Server struct {
	pb.UnimplementedUserServiceServer
	UserModel *model.UserModel
	JWTKey    []byte
}

// One message for an unknown email and a wrong password, so login does not reveal who has an account.
var errBadLogin = status.Error(codes.Unauthenticated, "wrong email or password")

func (s *Server) RegisterUser(ctx context.Context, req *pb.RegisterUserRequest) (*pb.RegisterUserResponse, error) {
	if req.Email == "" || req.Password == "" {
		return nil, status.Error(codes.InvalidArgument, "email and password are required")
	}
	userId := uuid.New().String()

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)

	if err != nil {
		return nil, err
	}

	user := model.User{
		UserID:   userId,
		Email:    req.Email,
		Password: string(hashedPassword),
		UserName: req.Name,
	}

	err = s.UserModel.CreateUser(ctx, &user)

	if errors.Is(err, model.ErrEmailTaken) {
		return nil, status.Error(codes.AlreadyExists, err.Error())
	}
	if err != nil {
		return nil, err
	}

	return &pb.RegisterUserResponse{UserId: userId}, nil
}

func (s *Server) LoginUser(ctx context.Context, req *pb.LoginUserRequest) (*pb.LoginUserResponse, error) {
	user, err := s.UserModel.GetUserByEmail(ctx, req.Email)

	if errors.Is(err, model.ErrNotFound) {
		return nil, errBadLogin
	}
	if err != nil {
		return nil, err
	}

	if bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.Password)) != nil {
		return nil, errBadLogin
	}

	tokenString, err := auth.Sign(s.JWTKey, user.UserID, user.Email, 24*time.Hour)

	if err != nil {
		return nil, err
	}

	return &pb.LoginUserResponse{Token: tokenString}, nil
}

func (s *Server) GetUserProfile(ctx context.Context, req *pb.GetUserProfileRequest) (*pb.GetUserProfileResponse, error) {
	if req.Email == "" {
		return nil, status.Error(codes.InvalidArgument, "email is required")
	}
	user, err := s.UserModel.GetUserByEmail(ctx, req.Email)

	if errors.Is(err, model.ErrNotFound) {
		return nil, status.Error(codes.NotFound, err.Error())
	}
	if err != nil {
		return nil, err
	}

	return &pb.GetUserProfileResponse{
		UserId: user.UserID,
		Email:  user.Email,
		Name:   user.UserName,
	}, nil
}
