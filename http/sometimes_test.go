package http_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/validation"
	"github.com/genesysflow/go-genesys/validation/rule"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type patchPostRequest struct {
	Title    validation.Sometimes[string] `json:"title" form:"title"`
	Priority validation.Sometimes[int]    `json:"priority" form:"priority"`
}

func (r *patchPostRequest) Rules() validation.Rules {
	return validation.Rules{
		validation.Field(&r.Title, rule.Required(), rule.Between(3, 20)),
		validation.Field(&r.Priority, rule.In(1, 2, 3)),
	}
}

type patchReply struct {
	status int
	errors map[string][]string
	seen   map[string]any
}

func patch(t *testing.T, contentType, body string) patchReply {
	t.Helper()
	k := formKernel(t)
	k.PATCH("/posts/1", func(ctx *genhttp.Context) error {
		req, err := genhttp.ValidateRequest[patchPostRequest](ctx)
		if err != nil {
			return err
		}
		return ctx.JSONResponse(map[string]any{
			"title_set": req.Title.Set, "title_null": req.Title.Null, "title": req.Title.Value,
			"priority_set": req.Priority.Set, "priority": req.Priority.Value,
		})
	})
	req := httptest.NewRequest("PATCH", "/posts/1", strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	resp, err := k.Fiber().Test(req, fiber.TestConfig{Timeout: 0})
	require.NoError(t, err)

	reply := patchReply{status: resp.StatusCode}
	if resp.StatusCode == 422 {
		var payload struct {
			Errors map[string][]string `json:"errors"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&payload))
		reply.errors = payload.Errors
	} else {
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&reply.seen))
	}
	return reply
}

// A field left out is not checked; one sent is, and null counts as sent.
func TestSometimesTellsAbsentFromNull(t *testing.T) {
	const jsonType = "application/json"

	absent := patch(t, jsonType, `{}`)
	require.Equal(t, 200, absent.status, absent.errors)
	assert.Equal(t, false, absent.seen["title_set"])

	partial := patch(t, jsonType, `{"priority": 2}`)
	require.Equal(t, 200, partial.status, partial.errors)
	assert.Equal(t, false, partial.seen["title_set"])
	assert.Equal(t, float64(2), partial.seen["priority"])

	null := patch(t, jsonType, `{"title": null}`)
	require.Equal(t, 422, null.status)
	assert.NotEmpty(t, null.errors["title"], "null is sent, and Required refuses it")

	short := patch(t, jsonType, `{"title": "ab", "priority": 9}`)
	require.Equal(t, 422, short.status)
	assert.NotEmpty(t, short.errors["title"])
	assert.NotEmpty(t, short.errors["priority"], "the rule sees the int, not the wrapper")

	valid := patch(t, jsonType, `{"title": "A fine title"}`)
	require.Equal(t, 200, valid.status, valid.errors)
	assert.Equal(t, true, valid.seen["title_set"])
	assert.Equal(t, "A fine title", valid.seen["title"])
}

func TestSometimesBindsFormBodies(t *testing.T) {
	const formType = "application/x-www-form-urlencoded"

	absent := patch(t, formType, `priority=1`)
	require.Equal(t, 200, absent.status, absent.errors)
	assert.Equal(t, false, absent.seen["title_set"])
	assert.Equal(t, float64(1), absent.seen["priority"])

	empty := patch(t, formType, `title=`)
	require.Equal(t, 422, empty.status, "an empty form value is null")
	assert.NotEmpty(t, empty.errors["title"])

	valid := patch(t, formType, `title=From+a+form`)
	require.Equal(t, 200, valid.status, valid.errors)
	assert.Equal(t, "From a form", valid.seen["title"])
}

type taggedSometimes struct {
	Title validation.Sometimes[string] `json:"title" validate:"required"`
}

// A validate tag cannot skip a field left out, so it is reported.
func TestSometimesRefusesAValidateTag(t *testing.T) {
	assert.PanicsWithError(t,
		"validation: taggedSometimes.Title is a Sometimes field with a validate tag, which cannot tell a field left out from an empty one; give it typed rules with validation.Field instead",
		func() { validation.New().Validate(&taggedSometimes{}) })
}

type pointerSometimes struct {
	Title *validation.Sometimes[string] `json:"title"`
}

// A pointer to a Sometimes is nil both when the field is left out and
// when it is null, so it is reported.
func TestSometimesRefusesAPointer(t *testing.T) {
	assert.PanicsWithError(t,
		"validation: pointerSometimes.Title is a pointer to a Sometimes, which is nil both when the field is left out and when it is sent as null; declare it as a validation.Sometimes value",
		func() { validation.New().Validate(&pointerSometimes{}) })
}
