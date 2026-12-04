package auth

import (
	"github.com/genesysflow/go-genesys/example/app/models"
	"github.com/genesysflow/go-genesys/validation"
	"github.com/genesysflow/go-genesys/validation/rule"
)

// LoginRequest is the login form's payload.
type LoginRequest struct {
	Email    string `json:"email" form:"email" validate:"required,email"`
	Password string `json:"password" form:"password" validate:"required"`
	Remember bool   `json:"remember" form:"remember"`
}

// RegisterRequest is the registration form's payload.
type RegisterRequest struct {
	Name  string `json:"name" form:"name"`
	Email string `json:"email" form:"email"`

	// The confirmed tag compares Password with PasswordConfirmation: a
	// check across two fields, which only a struct tag can see.
	Password             string `json:"password" form:"password" validate:"confirmed"`
	PasswordConfirmation string `json:"password_confirmation" form:"password_confirmation"`
}

// Rules validates the registration form. A registered address is
// refused here, with a message, rather than by the database's unique
// index as a server error.
func (r *RegisterRequest) Rules() validation.Rules {
	return validation.Rules{
		validation.Field(&r.Name, rule.Required(), rule.Between(2, 255)),
		validation.Field(&r.Email, rule.Required(), rule.Email(), rule.Max(255),
			rule.Unique(models.Users, models.Users.Email).Message("That email address is already registered.")),
		validation.Field(&r.Password, rule.Required(), rule.Min(8)),
	}
}

// ForgotPasswordRequest asks for the address to send a reset link to.
type ForgotPasswordRequest struct {
	Email string `json:"email" form:"email" validate:"required,email"`
}

// ResetPasswordRequest carries the token and the new password.
type ResetPasswordRequest struct {
	Token                string `json:"token" form:"token" validate:"required"`
	Email                string `json:"email" form:"email" validate:"required,email"`
	Password             string `json:"password" form:"password" validate:"required,min=8,confirmed"`
	PasswordConfirmation string `json:"password_confirmation" form:"password_confirmation"`
}
