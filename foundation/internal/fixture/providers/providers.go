// Package providers is a test fixture: an application provider package
// named like the framework's, holding a type named like one of the
// framework's providers - what every scaffolded application has.
package providers

import "github.com/genesysflow/go-genesys/contracts"

// AppServiceProvider records whether its lifecycle ran.
type AppServiceProvider struct {
	Registered bool
	Booted     bool
}

func (p *AppServiceProvider) Register(contracts.Application) error {
	p.Registered = true
	return nil
}

func (p *AppServiceProvider) Boot(contracts.Application) error {
	p.Booted = true
	return nil
}

func (p *AppServiceProvider) Provides() []string { return nil }
