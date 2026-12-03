package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	nethttp "net/http"
	netmail "net/mail"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	sestypes "github.com/aws/aws-sdk-go-v2/service/sesv2/types"
)

// SESClient is the part of the SES v2 client SESMailer uses - a
// *sesv2.Client, or a stand-in in tests.
type SESClient interface {
	SendEmail(ctx context.Context, input *sesv2.SendEmailInput, options ...func(*sesv2.Options)) (*sesv2.SendEmailOutput, error)
}

// SESMailer delivers messages through Amazon SES. The message goes as the
// same MIME the SMTP mailer sends, attachments included, with every
// recipient - Bcc too - named in the envelope.
//
//	client := sesv2.NewFromConfig(awsConfig)
//	mailer := mail.NewSESMailer(config, client)
//
// With driver: ses, the mail provider builds the client from the standard
// AWS configuration - AWS_REGION, credentials from the environment or the
// instance role - and mail.ses_region when set.
type SESMailer struct {
	config Config
	client SESClient
}

// NewSESMailer creates an SES mailer.
func NewSESMailer(config Config, client SESClient) *SESMailer {
	return &SESMailer{config: config, client: client}
}

// Send delivers the message through SES.
func (m *SESMailer) Send(message *Message) error {
	applyDefaults(message, m.config)
	raw, err := message.Bytes()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	from := message.from
	_, err = m.client.SendEmail(ctx, &sesv2.SendEmailInput{
		FromEmailAddress: &from,
		Destination: &sestypes.Destination{
			ToAddresses:  message.to,
			CcAddresses:  message.cc,
			BccAddresses: message.bcc,
		},
		Content: &sestypes.EmailContent{Raw: &sestypes.RawMessage{Data: raw}},
	})
	if err != nil {
		return fmt.Errorf("mail: SES: %w", err)
	}
	return nil
}

// ResendEndpoint is Resend's API for sending one email.
const ResendEndpoint = "https://api.resend.com/emails"

// ResendMailer delivers messages through Resend's API, authenticated with
// mail.resend_key (RESEND_API_KEY).
type ResendMailer struct {
	config   Config
	endpoint string
	client   *nethttp.Client
}

// NewResendMailer creates a Resend mailer.
func NewResendMailer(config Config) *ResendMailer {
	return &ResendMailer{
		config:   config,
		endpoint: ResendEndpoint,
		client:   &nethttp.Client{Timeout: 30 * time.Second},
	}
}

// WithEndpoint sends to another URL - a test server, a proxy.
func (m *ResendMailer) WithEndpoint(endpoint string) *ResendMailer {
	m.endpoint = endpoint
	return m
}

// resendEmail is the body Resend's API takes.
type resendEmail struct {
	From        string             `json:"from"`
	To          []string           `json:"to"`
	Cc          []string           `json:"cc,omitempty"`
	Bcc         []string           `json:"bcc,omitempty"`
	ReplyTo     string             `json:"reply_to,omitempty"`
	Subject     string             `json:"subject"`
	HTML        string             `json:"html,omitempty"`
	Text        string             `json:"text,omitempty"`
	Headers     map[string]string  `json:"headers,omitempty"`
	Attachments []resendAttachment `json:"attachments,omitempty"`
}

type resendAttachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"` // base64
	ContentType string `json:"content_type,omitempty"`
}

// Send delivers the message through Resend.
func (m *ResendMailer) Send(message *Message) error {
	if m.config.ResendKey == "" {
		return fmt.Errorf("mail: the resend driver needs mail.resend_key (RESEND_API_KEY)")
	}
	applyDefaults(message, m.config)
	if message.viewErr != nil {
		return message.viewErr
	}
	if err := message.validate(); err != nil {
		return err
	}

	from := message.from
	if message.fromName != "" {
		from = (&netmail.Address{Name: headerSafe(message.fromName), Address: message.from}).String()
	}
	email := resendEmail{
		From: from, To: message.to, Cc: message.cc, Bcc: message.bcc, ReplyTo: message.replyTo,
		Subject: headerSafe(message.subject), HTML: message.htmlBody, Text: message.textBody,
	}
	if len(message.headers) > 0 {
		email.Headers = make(map[string]string, len(message.headers))
		for key, value := range message.headers {
			email.Headers[headerSafe(key)] = headerSafe(value)
		}
	}
	for _, file := range message.attachments {
		email.Attachments = append(email.Attachments, resendAttachment{
			Filename:    headerSafe(file.filename),
			Content:     base64.StdEncoding.EncodeToString(file.content),
			ContentType: headerSafe(file.contentType),
		})
	}

	body, err := json.Marshal(email)
	if err != nil {
		return err
	}
	req, err := nethttp.NewRequest(nethttp.MethodPost, m.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.config.ResendKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("mail: Resend: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("mail: Resend answered %d: %s", resp.StatusCode, bytes.TrimSpace(detail))
	}
	return nil
}
