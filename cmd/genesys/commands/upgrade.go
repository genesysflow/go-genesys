package commands

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/mod/modfile"
)

// UpgradeCmd creates the 'upgrade' command.
func UpgradeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Upgrade Go-Genesys framework to the latest version",
		Long: `Upgrade the Go-Genesys framework dependency in the current project
to the latest version, then add the scaffolding files newer projects
start with and this one lacks - config/queue.yaml, config/cache.yaml,
config/mail.yaml and database/schema/. A file the project already has is
never touched.

Example:
  genesys upgrade`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUpgrade()
		},
	}

	return cmd
}

func runUpgrade() error {
	// Check if go.mod exists
	if _, err := os.Stat("go.mod"); os.IsNotExist(err) {
		return fmt.Errorf("go.mod not found. Are you in a Go-Genesys project directory?")
	}

	// Check if go-genesys is in go.mod
	content, err := os.ReadFile("go.mod")
	if err != nil {
		return fmt.Errorf("failed to read go.mod: %w", err)
	}
	if !strings.Contains(string(content), "github.com/genesysflow/go-genesys") {
		return fmt.Errorf("go-genesys dependency not found in go.mod")
	}

	fmt.Println("Upgrading Go-Genesys framework...")

	// Fetch the latest release: pinning to the installed CLI's own
	// foundation.Version would silently DOWNGRADE projects already on a
	// newer framework than the CLI binary.
	getCmd := exec.Command("go", "get", "github.com/genesysflow/go-genesys@latest")
	getCmd.Stdout = os.Stdout
	getCmd.Stderr = os.Stderr
	if err := getCmd.Run(); err != nil {
		return fmt.Errorf("failed to update dependency: %w", err)
	}

	// Run go mod tidy
	fmt.Println("Running go mod tidy...")
	tidyCmd := exec.Command("go", "mod", "tidy")
	tidyCmd.Stdout = os.Stdout
	tidyCmd.Stderr = os.Stderr
	if err := tidyCmd.Run(); err != nil {
		return fmt.Errorf("go mod tidy failed: %w", err)
	}

	added, err := addMissingScaffold(".")
	if err != nil {
		return fmt.Errorf("adding the new scaffolding files: %w", err)
	}
	for _, path := range added {
		fmt.Println("Added: " + path)
	}

	fmt.Println("\n✓ Upgraded Go-Genesys to the latest release")
	return nil
}

// upgradeFiles are the scaffolding files an existing project is given
// when it lacks them: the configuration whose absence silently falls
// back to a default the developer never chose. Each one's defaults are
// the framework's own, so adding it changes nothing until it is edited.
var upgradeFiles = []string{
	"config/queue.yaml",
	"config/cache.yaml",
	"config/mail.yaml",
}

// addMissingScaffold writes the upgrade files and the schema directory
// into the project at dir where they are missing, never replacing what
// is there. It returns what it added.
func addMissingScaffold(dir string) ([]string, error) {
	goMod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	data := projectData(abs, modfile.ModulePath(goMod))

	var added []string
	for _, path := range upgradeFiles {
		target := filepath.Join(dir, filepath.FromSlash(path))
		if _, err := os.Stat(target); err == nil {
			continue
		}
		content, err := loadTemplate(scaffoldFiles[path])
		if err != nil {
			return added, err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return added, err
		}
		if err := generateFile(target, content, data); err != nil {
			return added, err
		}
		added = append(added, path)
	}

	schema := filepath.Join(dir, "database", "schema")
	if _, err := os.Stat(schema); err != nil {
		if err := os.MkdirAll(schema, 0o755); err != nil {
			return added, err
		}
		if err := os.WriteFile(filepath.Join(schema, ".gitkeep"), nil, 0o644); err != nil {
			return added, err
		}
		added = append(added, "database/schema/")
	}
	return added, nil
}
