package mail

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeSES struct {
	input *sesv2.SendEmailInput
	err   error
}

func (f *fakeSES) SendEmail(_ context.Context, input *sesv2.SendEmailInput, _ ...func(*sesv2.Options)) (*sesv2.SendEmailOutput, error) {
	f.input = input
	return &sesv2.SendEmailOutput{}, f.err
}

func TestSESMailerSendsTheMIMEMessageToEveryRecipient(t *testing.T) {
	client := &fakeSES{}
	mailer := NewSESMailer(Config{FromAddress: "shop@example.test", FromName: "Shop"}, client)

	message := NewMessage().To("ana@example.test").Bcc("audit@example.test").
		Subject("Your receipt").Text("Thanks!").Attach("receipt.txt", []byte("total: 3"))
	require.NoError(t, mailer.Send(message))

	require.NotNil(t, client.input)
	assert.Equal(t, "shop@example.test", *client.input.FromEmailAddress)
	assert.Equal(t, []string{"ana@example.test"}, client.input.Destination.ToAddresses)
	assert.Equal(t, []string{"audit@example.test"}, client.input.Destination.BccAddresses, "Bcc travels in the envelope")
	raw := string(client.input.Content.Raw.Data)
	assert.Contains(t, raw, "Subject: Your receipt")
	assert.Contains(t, raw, "receipt.txt")
	assert.NotContains(t, raw, "audit@example.test", "and not in the headers")

	client.err = errors.New("throttled")
	assert.ErrorContains(t, mailer.Send(NewMessage().To("ana@example.test").Text("again")), "SES: throttled")
}

// The SES mailer refuses what the message builder refuses.
func TestSESMailerRefusesAnInjectedAddress(t *testing.T) {
	client := &fakeSES{}
	err := NewSESMailer(Config{FromAddress: "shop@example.test"}, client).
		Send(NewMessage().To("ana@example.test\r\nBcc: everyone@example.test").Text("hi"))
	require.Error(t, err)
	assert.Nil(t, client.input, "nothing was sent")
}

func TestResendMailerPostsTheMessage(t *testing.T) {
	var (
		auth string
		got  map[string]any
	)
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		auth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		require.NoError(t, json.Unmarshal(body, &got))
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"id":"re_123"}`))
	}))
	defer server.Close()

	mailer := NewResendMailer(Config{ResendKey: "re_key", FromAddress: "shop@example.test", FromName: "Shop"}).WithEndpoint(server.URL)
	message := NewMessage().To("ana@example.test").Cc("ben@example.test").
		Subject("Your receipt").HTML("<p>Thanks!</p>").Attach("receipt.txt", []byte("total: 3"), "text/plain").
		Header("X-Order", "7\r\nBcc: evil@example.test")
	require.NoError(t, mailer.Send(message))

	assert.Equal(t, "Bearer re_key", auth)
	assert.Equal(t, `"Shop" <shop@example.test>`, got["from"])
	assert.Equal(t, []any{"ana@example.test"}, got["to"])
	assert.Equal(t, []any{"ben@example.test"}, got["cc"])
	assert.Equal(t, "<p>Thanks!</p>", got["html"])
	assert.Equal(t, map[string]any{"X-Order": "7Bcc: evil@example.test"}, got["headers"], "no header smuggles a line break")
	attachments := got["attachments"].([]any)
	require.Len(t, attachments, 1)
	assert.Equal(t, "dG90YWw6IDM=", attachments[0].(map[string]any)["content"])
}

func TestResendMailerReportsARefusal(t *testing.T) {
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		w.WriteHeader(422)
		_, _ = w.Write([]byte(`{"message":"invalid from"}`))
	}))
	defer server.Close()

	err := NewResendMailer(Config{ResendKey: "re_key", FromAddress: "shop@example.test"}).WithEndpoint(server.URL).
		Send(NewMessage().To("ana@example.test").Text("hi"))
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "422") && strings.Contains(err.Error(), "invalid from"), err.Error())

	err = NewResendMailer(Config{FromAddress: "shop@example.test"}).Send(NewMessage().To("ana@example.test").Text("hi"))
	assert.ErrorContains(t, err, "resend_key")
}

// A display name with a comma or a quote stays one address.
func TestResendMailerQuotesTheSendersName(t *testing.T) {
	var got map[string]any
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		body, _ := io.ReadAll(r.Body)
		require.NoError(t, json.Unmarshal(body, &got))
	}))
	defer server.Close()

	mailer := NewResendMailer(Config{ResendKey: "re_key", FromAddress: "shop@example.test"}).WithEndpoint(server.URL)
	require.NoError(t, mailer.Send(NewMessage().From("shop@example.test", `Ana, "the" Shop`).To("ana@example.test").Text("hi")))
	assert.Equal(t, `"Ana, \"the\" Shop" <shop@example.test>`, got["from"])
}
