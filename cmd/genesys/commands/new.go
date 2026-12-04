package commands

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"text/template"

	"github.com/genesysflow/go-genesys/crypt"
	"github.com/genesysflow/go-genesys/foundation"
	"github.com/genesysflow/go-genesys/templates"
	"github.com/spf13/cobra"
)

// TemplateData holds data for template rendering.
type TemplateData struct {
	Name       string
	Package    string
	ModulePath string
	LowerName  string
	RouteName  string
	TableName  string

	// AppKey is the application key written into .env.
	AppKey string
}

// NewCmd creates the 'new' command.
func NewCmd() *cobra.Command {
	var moduleName string

	cmd := &cobra.Command{
		Use:   "new <project-name>",
		Short: "Create a new Go-Genesys project",
		Long: `Create a new Go-Genesys project with the recommended directory structure
and basic configuration files, its application key already set.

Example:
  genesys new myapp
  genesys new myapp --module github.com/username/myapp`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			projectName := args[0]

			if moduleName == "" {
				moduleName = filepath.Base(projectName)
			}

			return createProject(projectName, moduleName)
		},
	}

	cmd.Flags().StringVarP(&moduleName, "module", "m", "", "Go module name (default: project name)")

	return cmd
}

// scaffoldDirs are the directories a new project starts with. Those in
// keptDirs hold a .gitkeep, so an empty one survives a commit.
var scaffoldDirs = []string{
	"app/controllers",
	"app/middleware",
	"app/providers",
	"database/migrations",
	"database/schema",
	"bootstrap",
	"config",
	"routes",
	"tests",
	"storage/logs",
	"storage/cache",
	"storage/sessions",
}

var keptDirs = []string{
	"database/schema",
	"storage/logs",
	"storage/cache",
	"storage/sessions",
}

// scaffoldFiles are the files a new project starts with, as path ->
// template.
var scaffoldFiles = map[string]string{
	"main.go":                               "main.go.tmpl",
	"bootstrap/app.go":                      "bootstrap_app.go.tmpl",
	"app/providers/app_service_provider.go": "app_service_provider.go.tmpl",
	"database/migrations/migrations.go":     "migrations.go.tmpl",
	"routes/web.go":                         "routes_web.go.tmpl",
	"routes/api.go":                         "routes_api.go.tmpl",
	"tests/app_test.go":                     "app_test.go.tmpl",
	".env":                                  "env.tmpl",
	".env.example":                          "env.tmpl",
	".gitignore":                            "gitignore.tmpl",
	"README.md":                             "readme.md.tmpl",
	"AGENTS.md":                             "agents.md.tmpl",
	"config/app.yaml":                       "config_app.yaml.tmpl",
	"config/logging.yaml":                   "config_logging.yaml.tmpl",
	"config/session.yaml":                   "config_session.yaml.tmpl",
	"config/database.yaml":                  "config_database.yaml.tmpl",
	"config/filesystem.yaml":                "config_filesystem.yaml.tmpl",
	"config/queue.yaml":                     "config_queue.yaml.tmpl",
	"config/cache.yaml":                     "config_cache.yaml.tmpl",
	"config/mail.yaml":                      "config_mail.yaml.tmpl",
}

// projectData is the template data for a project in dir.
func projectData(dir, moduleName string) TemplateData {
	name := filepath.Base(dir)
	return TemplateData{
		Name:       toPascalCase(name),
		Package:    moduleName,
		ModulePath: moduleName,
		LowerName:  strings.ToLower(name),
	}
}

func createProject(name, moduleName string) error {
	fmt.Printf("Creating new Go-Genesys project: %s\n", name)

	// Create project directory
	if err := os.MkdirAll(name, 0755); err != nil {
		return fmt.Errorf("failed to create project directory: %w", err)
	}

	for _, dir := range scaffoldDirs {
		if err := os.MkdirAll(filepath.Join(name, dir), 0755); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
	}
	for _, dir := range keptDirs {
		gitkeepPath := filepath.Join(name, dir, ".gitkeep")
		if err := os.WriteFile(gitkeepPath, []byte{}, 0644); err != nil {
			return fmt.Errorf("failed to create .gitkeep in %s: %w", dir, err)
		}
	}

	data := projectData(name, moduleName)

	for filename, tmplFilename := range scaffoldFiles {
		tmplContent, err := loadTemplate(tmplFilename)
		if err != nil {
			return fmt.Errorf("failed to load template %s: %w", tmplFilename, err)
		}
		fileData := data
		// The key is the project's own: set in .env, never in the
		// .env.example that gets committed.
		if filename == ".env" {
			fileData.AppKey = crypt.GenerateKey()
		}
		if err := generateFile(filepath.Join(name, filename), tmplContent, fileData); err != nil {
			return fmt.Errorf("failed to create %s: %w", filename, err)
		}
	}

	if err := os.WriteFile(filepath.Join(name, "go.mod"), []byte(goMod(moduleName)), 0644); err != nil {
		return fmt.Errorf("failed to create go.mod: %w", err)
	}

	fmt.Printf("\n✓ Project created successfully!\n\n")
	fmt.Printf("Next steps:\n")
	fmt.Printf("  cd %s\n", name)
	fmt.Printf("  go mod tidy\n")
	fmt.Printf("  go run . migrate\n")
	fmt.Printf("  go run . serve\n\n")
	fmt.Printf("Generators work from here, even while the application does not build:\n")
	fmt.Printf("  genesys make:model Post -m\n\n")

	return nil
}

// minimumGo is the oldest toolchain the framework builds with - the go
// directive of its own go.mod - and so the one a new project must
// declare: an older one fails the moment the framework is downloaded.
const minimumGo = "1.26.0"

// goMod returns a new project's go.mod, pinned to this release of the
// framework.
func goMod(moduleName string) string {
	return fmt.Sprintf(`module %s

go %s

require (
	github.com/genesysflow/go-genesys v%s
	github.com/spf13/cobra v1.10.2
)
`, moduleName, minimumGo, foundation.Version)
}

// generateFile renders a template to path. Go files are gofmt-formatted,
// so a new project passes a formatting check before anyone has edited it.
func generateFile(path, tmplContent string, data TemplateData) error {
	tmpl, err := template.New("file").Parse(tmplContent)
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return err
	}

	content := buf.Bytes()
	if strings.HasSuffix(path, ".go") {
		if content, err = format.Source(content); err != nil {
			return fmt.Errorf("generating %s: %w", path, err)
		}
	}
	return os.WriteFile(path, content, 0o644)
}

// Utility Functions
// =============================================================================

func toPascalCase(s string) string {
	words := strings.FieldsFunc(s, func(r rune) bool {
		return r == '_' || r == '-' || r == ' '
	})

	for i, word := range words {
		if len(word) > 0 {
			words[i] = strings.ToUpper(string(word[0])) + strings.ToLower(word[1:])
		}
	}

	return strings.Join(words, "")
}

// getTemplatesDir returns the path to the templates directory.
// It tries to find it relative to the current working directory first,
// then relative to the command file location.
func getTemplatesDir() (string, error) {
	// Try current working directory first
	cwd, err := os.Getwd()
	if err == nil {
		templatesPath := filepath.Join(cwd, "templates")
		if _, err := os.Stat(templatesPath); err == nil {
			return templatesPath, nil
		}
	}

	// Try relative to command file location
	_, filename, _, _ := runtime.Caller(0)
	cmdDir := filepath.Dir(filename)
	templatesPath := filepath.Join(cmdDir, "../../../templates")
	if _, err := os.Stat(templatesPath); err == nil {
		return templatesPath, nil
	}

	return "", fmt.Errorf("templates directory not found")
}

// loadTemplate loads a template from the copy embedded in the binary,
// so a release-built `genesys` scaffolds identically anywhere - it no
// longer depends on (or gets confused by) a templates/ directory that
// happens to exist in the working directory. The on-disk lookup remains
// only as a fallback for templates not yet embedded.
func loadTemplate(filename string) (string, error) {
	if content, err := templates.FS.ReadFile(filename); err == nil {
		return string(content), nil
	}

	templatesDir, err := getTemplatesDir()
	if err != nil {
		return "", fmt.Errorf("template %s is not embedded and no templates directory was found", filename)
	}
	content, err := os.ReadFile(filepath.Join(templatesDir, filename))
	if err != nil {
		return "", fmt.Errorf("failed to read template %s: %w", filename, err)
	}
	return string(content), nil
}
