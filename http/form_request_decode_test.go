package http_test

import (
	"testing"
	"time"

	genhttp "github.com/genesysflow/go-genesys/http"
	"github.com/genesysflow/go-genesys/validation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type linkAddress struct {
	Zip int `json:"zip"`
}

type storeLink struct {
	Target    string                           `json:"target_url" validate:"required"`
	ExpiresAt *time.Time                       `json:"expires_at"`
	Opens     validation.Sometimes[*time.Time] `json:"opens_at"`
	Limit     int                              `json:"limit"`
	Small     int8                             `json:"small"`
	Ratio     float64                          `json:"ratio"`
	Public    bool                             `json:"public"`
	Tags      []string                         `json:"tags"`
	Address   linkAddress                      `json:"address"`
}

func (r *storeLink) Attributes() map[string]string {
	return map[string]string{"expires_at": "expiry"}
}

type guardedLink struct {
	Limit int  `json:"limit"`
	Small int8 `json:"small"`
}

func (r *guardedLink) Authorize(ctx *genhttp.Context) bool {
	return ctx.Request().Header("X-Role") == "admin"
}

func decodeKernel(t *testing.T) *genhttp.Kernel {
	return interfaceKernel(t, func(k *genhttp.Kernel) {
		k.POST("/links", func(ctx *genhttp.Context) error {
			if _, err := genhttp.ValidateRequest[storeLink](ctx); err != nil {
				return err
			}
			return ctx.String("ok")
		})
		k.POST("/guarded", func(ctx *genhttp.Context) error {
			if _, err := genhttp.ValidateRequest[guardedLink](ctx); err != nil {
				return err
			}
			return ctx.String("ok")
		})
	})
}

// A value of the wrong kind used to answer 400 "The request payload could
// not be parsed." without naming the field. It is now a 422 in the
// validation shape, under the field's json name - every bad field, not
// only the first.
func TestAJSONValueOfTheWrongKindIsAValidationFailure(t *testing.T) {
	k := decodeKernel(t)

	status, payload := postJSON(t, k, "/links", `{"target_url":"https://x.test","expires_at":"garbage","opens_at":"soon","limit":"ten"}`)
	require.Equal(t, 422, status, payload)
	assert.Equal(t, "The given data was invalid.", payload["message"])
	assert.Equal(t, map[string]any{
		"expires_at": []any{"expiry must be a date in RFC 3339 format, as 2006-01-02T15:04:05Z"},
		"opens_at":   []any{"Opens At must be a date in RFC 3339 format, as 2006-01-02T15:04:05Z"},
		"limit":      []any{"Limit must be an integer"},
	}, payload["errors"])

	for body, want := range map[string]map[string]any{
		`{"ratio":"half"}`:         {"ratio": []any{"Ratio must be a number"}},
		`{"public":"yes"}`:         {"public": []any{"Public must be true or false"}},
		`{"target_url":5}`:         {"target_url": []any{"Target Url must be a string"}},
		`{"tags":"a,b"}`:           {"tags": []any{"Tags must be a list"}},
		`{"address":{"zip":"x"}}`:  {"address.zip": []any{"Address.Zip must be an integer"}},
		`{"limit":1.5}`:            {"limit": []any{"Limit must be an integer"}},
		`{"limit":1e30}`:           {"limit": []any{"Limit must be an integer"}},
		`{"small":300}`:            {"small": []any{"Small is out of range"}},
		`{"Expires_At":"garbage"}`: {"expires_at": []any{"expiry must be a date in RFC 3339 format, as 2006-01-02T15:04:05Z"}},
	} {
		status, payload := postJSON(t, k, "/links", body)
		require.Equal(t, 422, status, body)
		assert.Equal(t, want, payload["errors"], body)
	}
}

// A body that is not JSON, or not a JSON object, is still a 400.
func TestABodyThatIsNotAJSONObjectIsStillABadRequest(t *testing.T) {
	k := decodeKernel(t)
	for _, body := range []string{`{"limit":`, `not json`, `[1,2]`, `"text"`} {
		status, payload := postJSON(t, k, "/links", body)
		assert.Equal(t, 400, status, body)
		assert.Equal(t, "The request payload could not be parsed.", payload["message"], body)
	}
}

// A caller the request does not authorize learns nothing of its fields.
func TestAWrongKindOfValueIsNotReportedToAnUnauthorizedCaller(t *testing.T) {
	k := decodeKernel(t)
	status, _ := postJSON(t, k, "/guarded", `{"limit":"ten"}`)
	assert.Equal(t, 403, status)
}

type recursiveLink struct {
	//lint:ignore U1000 the self-embedding is what the test exercises
	*recursiveLink
	Limit int `json:"limit"`
}

type quotedID struct {
	ID    int64 `json:"id,string"`
	Limit int   `json:"limit"`
}

// A request type that embeds itself still gets its field-level 422,
// rather than recursing forever while the bad field is looked for.
func TestAJSONFailureInASelfEmbeddingRequestIsNamed(t *testing.T) {
	k := interfaceKernel(t, func(k *genhttp.Kernel) {
		k.POST("/recursive", func(ctx *genhttp.Context) error {
			if _, err := genhttp.ValidateRequest[recursiveLink](ctx); err != nil {
				return err
			}
			return ctx.String("ok")
		})
	})

	status, payload := postJSON(t, k, "/recursive", `{"limit":"ten"}`)
	require.Equal(t, 422, status, payload)
	assert.Equal(t, map[string]any{"limit": []any{"Limit must be an integer"}}, payload["errors"])
}

// A field's json tag options apply when the bad fields are named: a
// quoted id the binder accepts is not blamed, and an unquoted one is.
func TestJSONTagOptionsApplyWhenNamingBadFields(t *testing.T) {
	k := interfaceKernel(t, func(k *genhttp.Kernel) {
		k.POST("/quoted", func(ctx *genhttp.Context) error {
			if _, err := genhttp.ValidateRequest[quotedID](ctx); err != nil {
				return err
			}
			return ctx.String("ok")
		})
	})

	status, payload := postJSON(t, k, "/quoted", `{"id":"42","limit":"ten"}`)
	require.Equal(t, 422, status, payload)
	assert.Equal(t, map[string]any{"limit": []any{"Limit must be an integer"}}, payload["errors"])

	status, payload = postJSON(t, k, "/quoted", `{"id":42,"limit":"ten"}`)
	require.Equal(t, 422, status, payload)
	errs, _ := payload["errors"].(map[string]any)
	assert.Contains(t, errs, "id")
	assert.Contains(t, errs, "limit")
}
