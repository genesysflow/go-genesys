package providers

import (
	"context"
	"fmt"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	facademail "github.com/genesysflow/go-genesys/facades/mail"
	"github.com/genesysflow/go-genesys/mail"
)

// MailServiceProvider registers the mailer.
//
// Configuration (config/mail.yaml):
//
//	driver: log            # smtp, ses, resend, log, array
//	host: smtp.example.com
//	port: 587
//	username: ${MAIL_USERNAME:}
//	password: ${MAIL_PASSWORD:}
//	encryption: starttls   # tls, starttls, none
//	from_address: hello@example.com
//	from_name: My App
//	resend_key: ${RESEND_API_KEY:}   # driver: resend
//	ses_region: ${AWS_REGION:}       # driver: ses; credentials as the AWS SDK finds them
type MailServiceProvider struct {
	BaseProvider

	// Config is optional mail configuration.
	Config *mail.Config
}

// Register registers the mail services.
func (p *MailServiceProvider) Register(app contracts.Application) error {
	p.app = app
	return nil
}

// Boot builds the configured mailer.
func (p *MailServiceProvider) Boot(app contracts.Application) error {
	cfg := mail.Config{}
	if p.Config != nil {
		cfg = *p.Config
	} else {
		appCfg := app.GetConfig()
		cfg.Driver = appCfg.GetString("mail.driver")
		cfg.Host = appCfg.GetString("mail.host")
		cfg.Port = appCfg.GetInt("mail.port")
		cfg.Username = appCfg.GetString("mail.username")
		cfg.Password = appCfg.GetString("mail.password")
		cfg.Encryption = appCfg.GetString("mail.encryption")
		cfg.FromAddress = appCfg.GetString("mail.from_address")
		cfg.FromName = appCfg.GetString("mail.from_name")
		cfg.ResendKey = appCfg.GetString("mail.resend_key")
		cfg.SESRegion = appCfg.GetString("mail.ses_region")
	}

	var mailer mail.Mailer
	switch cfg.Driver {
	case "smtp":
		mailer = mail.NewSMTPMailer(cfg)
	case "ses":
		client, err := sesClient(cfg)
		if err != nil {
			return fmt.Errorf("mail: the ses driver could not load the AWS configuration: %w", err)
		}
		mailer = mail.NewSESMailer(cfg, client)
	case "resend":
		if cfg.ResendKey == "" {
			return fmt.Errorf("mail: the resend driver needs mail.resend_key (RESEND_API_KEY)")
		}
		mailer = mail.NewResendMailer(cfg)
	case "array":
		mailer = mail.NewArrayMailer(cfg)
	default:
		// Log driver is the safe default: no mail leaves the machine.
		logger, _ := container.Resolve[contracts.Logger](app)
		mailer = mail.NewLogMailer(cfg, logger)
	}

	app.BindValue("mailer", mailer)
	facademail.SetInstance(mailer)
	mail.SetDefaultMailer(mailer) // queued mail delivers through this

	return nil
}

// sesClient builds an SES client from the standard AWS configuration.
func sesClient(cfg mail.Config) (*sesv2.Client, error) {
	var options []func(*awsconfig.LoadOptions) error
	if cfg.SESRegion != "" {
		options = append(options, awsconfig.WithRegion(cfg.SESRegion))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(), options...)
	if err != nil {
		return nil, err
	}
	return sesv2.NewFromConfig(awsCfg), nil
}

// Provides returns the services this provider registers.
func (p *MailServiceProvider) Provides() []string {
	return []string{
		"mailer",
	}
}
