package providers

import (
	"fmt"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/facades/storage"
	"github.com/genesysflow/go-genesys/filesystem"
)

// FilesystemServiceProvider registers filesystem services.
type FilesystemServiceProvider struct{}

// Register registers the filesystem services.
func (p *FilesystemServiceProvider) Register(app contracts.Application) error {
	// Register the filesystem manager
	app.Singleton("filesystem", func(app contracts.Application) (contracts.FilesystemFactory, error) {
		return filesystem.NewManager(app.GetConfig()), nil
	})

	// Register the default disk driver
	app.Singleton("filesystem.disk", func(app contracts.Application) (contracts.Filesystem, error) {
		service := app.MustMake("filesystem")
		manager, ok := service.(contracts.FilesystemFactory)
		if !ok {
			return nil, fmt.Errorf("filesystem service is not of type contracts.FilesystemFactory")
		}
		return manager.Disk(), nil
	})

	return nil
}

// Boot bootstraps the filesystem services.
//
// A disk with no driver or an unknown one, and a default disk that is not
// configured, stop the boot; no config/filesystem.yaml has nothing to check.
func (p *FilesystemServiceProvider) Boot(app contracts.Application) error {
	service := app.MustMake("filesystem")
	manager, ok := service.(contracts.FilesystemFactory)
	if !ok {
		return fmt.Errorf("filesystem service is not of type contracts.FilesystemFactory")
	}
	storage.SetInstance(manager)

	// A disk with an unknown driver, or a default naming no disk, would
	// otherwise panic on first use. Checked once every provider has
	// booted, so a driver an application provider adds with Extend counts.
	if checker, ok := manager.(interface{ CheckConfig() error }); ok {
		return afterBoot(app, func(contracts.Application) error { return checker.CheckConfig() })
	}
	return nil
}

// Provides returns the services this provider registers.
func (p *FilesystemServiceProvider) Provides() []string {
	return []string{
		"filesystem",
		"filesystem.disk",
	}
}
