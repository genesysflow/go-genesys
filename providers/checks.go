package providers

import (
	"github.com/genesysflow/go-genesys/contracts"
)

// afterBoot runs check once every provider has booted, when the
// application can say so (foundation.Application.AfterBoot), so the
// configuration is checked against what an application provider adds
// after this one booted - a cache store it registers, a disk driver it
// extends. Elsewhere the check runs at once.
func afterBoot(app contracts.Application, check func(contracts.Application) error) error {
	if checker, ok := app.(interface {
		AfterBoot(func(contracts.Application) error) error
	}); ok {
		return checker.AfterBoot(check)
	}
	return check(app)
}
