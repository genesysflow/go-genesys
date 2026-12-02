package http_test

import (
	"testing"

	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/validation"
	"github.com/genesysflow/go-genesys/validation/rule"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type taggedPost struct {
	Title  string `json:"title" validate:"required,min=3,max=120"`
	Body   string `json:"body" validate:"required,min=20"`
	Status string `json:"status" validate:"omitempty,oneof=draft published"`
	Role   string `json:"role" validate:"prohibited"`
}

func (r *taggedPost) Messages() map[string]string {
	return map[string]string{"title.required": "Give the post a title."}
}

func (r *taggedPost) Attributes() map[string]string {
	return map[string]string{"body": "post body"}
}

type typedPost struct {
	Title  string `json:"title"`
	Body   string `json:"body"`
	Status string `json:"status"`
	Role   string `json:"role"`
}

func (r *typedPost) Rules() validation.Rules {
	return validation.Rules{
		validation.Field(&r.Title, rule.Required().Message("Give the post a title."), rule.Between(3, 120)),
		validation.Field(&r.Body, rule.Required(), rule.Min(20)).As("post body"),
		validation.Field(&r.Status, rule.Optional(), rule.In("draft", "published")),
		validation.Field(&r.Role, rule.Prohibited()),
	}
}

// The typed rules are the tags' rules, so a client cannot tell which a
// form used: the same status, the same fields, the same words.
func TestTypedRulesAnswerExactlyAsTagsDo(t *testing.T) {
	k := interfaceKernel(t, func(k *genhttp.Kernel) {
		k.POST("/tagged", func(ctx *genhttp.Context) error {
			_, err := genhttp.ValidateRequest[taggedPost](ctx)
			if err != nil {
				return err
			}
			return ctx.String("ok")
		})
		k.POST("/typed", func(ctx *genhttp.Context) error {
			_, err := genhttp.ValidateRequest[typedPost](ctx)
			if err != nil {
				return err
			}
			return ctx.String("ok")
		})
	})

	for _, body := range []string{
		`{}`,
		`{"title":"Hi","body":"short","status":"lost"}`,
		`{"title":"A fine title","body":"short"}`,
		`{"title":"A fine title","body":"long enough to say something","status":"draft"}`,
		`{"title":"A fine title","body":"long enough to say something","role":"admin"}`,
	} {
		taggedStatus, tagged := postJSON(t, k, "/tagged", body)
		typedStatus, typed := postJSON(t, k, "/typed", body)
		assert.Equal(t, taggedStatus, typedStatus, body)
		assert.Equal(t, tagged, typed, body)
	}

	status, payload := postJSON(t, k, "/typed", `{"title":"Hi","body":"short"}`)
	require.Equal(t, 422, status)
	assert.NotEmpty(t, payload)
}
