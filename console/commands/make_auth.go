package commands

import (
	"errors"
	"fmt"
	"go/format"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/genesysflow/go-genesys/console/cli"
	"github.com/genesysflow/go-genesys/contracts"
)

// authScaffoldFiles are the files make:auth always writes, as
// template -> path relative to the application root. It refuses to run
// while any of them exists.
var authScaffoldFiles = []struct {
	template string
	path     string
}{
	{"auth_controller.go.tmpl", "app/http/auth/controller.go"},
	{"auth_requests.go.tmpl", "app/http/auth/requests.go"},
	{"auth_routes.go.tmpl", "app/http/auth/routes.go"},
	{"auth_wiring.go.tmpl", "app/http/auth/wiring.go"},
	{"auth_login.html.tmpl", "resources/views/auth/login.html"},
	{"auth_register.html.tmpl", "resources/views/auth/register.html"},
	{"auth_forgot_password.html.tmpl", "resources/views/auth/forgot_password.html"},
	{"auth_reset_password.html.tmpl", "resources/views/auth/reset_password.html"},
}

// authSupportFiles are what the scaffolding needs around it. Each is
// written only when the application does not have one already.
var authSupportFiles = []struct {
	template string
	path     string
}{
	{"auth_user_model.go.tmpl", "app/models/user.go"},
	{"auth_layout.html.tmpl", "resources/views/layouts/app.html"},
	{"config_view.yaml.tmpl", "config/view.yaml"},
}

// MakeAuthCommand scaffolds the authentication flows - login, register,
// logout, "remember me" and password reset - as controllers, requests,
// routes and views, Laravel's Breeze-style starter, along with what they
// need and the application lacks: the User model, the users and
// password_reset_tokens migrations, a layout and config/view.yaml. It
// then wires them in: WithAuth in bootstrap/app.go, and the routes in
// routes/web.go.
//
// Everything it writes is ordinary application code.
func MakeAuthCommand(app contracts.Application) *cli.Command {
	return makeAuthCommand(appRoot(app))
}

func makeAuthCommand(root projectRoot) *cli.Command {
	return &cli.Command{
		Name:        "make:auth",
		Description: "Scaffold the login, registration and password-reset flows",
		Handle: func(c *cli.Context) error {
			base, err := root()
			if err != nil {
				return err
			}
			return scaffoldAuth(c.Cobra().OutOrStdout(), base)
		},
	}
}

func scaffoldAuth(out io.Writer, base string) error {
	module, err := appModule(base)
	if err != nil {
		return fmt.Errorf("make:auth: the scaffolding imports app/models, so it needs the application's module path: %w", err)
	}

	// Nothing is written until every target is clear and the user model
	// is usable, so a half-written scaffold never has to be untangled.
	for _, file := range authScaffoldFiles {
		if exists(filepath.Join(base, filepath.FromSlash(file.path))) {
			return fmt.Errorf("make:auth: %s already exists; move it aside first", file.path)
		}
	}
	user, haveUser, err := existingUser(base)
	if err != nil {
		return err
	}
	if haveUser {
		for _, field := range []string{"Name", "Email", "Password"} {
			if user.Fields[field] != "string" {
				return fmt.Errorf("make:auth: models.User has no %s string field; the scaffolding stores the registration form's name, email and password hash on it", field)
			}
		}
	}

	data := map[string]any{"Module": module, "Users": descriptorName("User")}
	write := func(template, path string) error {
		content, err := render(template, data)
		if err != nil {
			return err
		}
		if err := writeGenerated(filepath.Join(base, filepath.FromSlash(path)), content); err != nil {
			return fmt.Errorf("make:auth: %w", err)
		}
		fmt.Fprintln(out, "✓ Created: "+path)
		return nil
	}

	for _, file := range authSupportFiles {
		if exists(filepath.Join(base, filepath.FromSlash(file.path))) {
			continue
		}
		if file.path == "app/models/user.go" && haveUser {
			continue
		}
		if err := write(file.template, file.path); err != nil {
			return err
		}
	}
	for _, file := range authScaffoldFiles {
		if err := write(file.template, file.path); err != nil {
			return err
		}
	}

	// rule.Unique(models.Users, models.Users.Email) needs the descriptors.
	writeDescriptors(out, base, filepath.Join(base, "app", "models"))

	usersExisted := hasMigration(base, "create_users_table")
	for _, migration := range []struct{ name, template string }{
		{"create_users_table", "auth_users_migration.go.tmpl"},
		{"create_password_reset_tokens_table", "auth_password_resets_migration.go.tmpl"},
	} {
		if hasMigration(base, migration.name) {
			continue
		}
		if _, err := newMigration(out, base, migration.name, migration.template, nil); err != nil {
			return err
		}
	}

	wiredAuth := wireAuthProvider(out, base, module)
	wiredRoutes := wireAuthRoutes(out, base, module)

	fmt.Fprintln(out)
	fmt.Fprintln(out, "Authentication scaffolding written.")
	if !wiredAuth {
		fmt.Fprintln(out, "Add the user provider to bootstrap/app.go:")
		fmt.Fprintln(out, "    WithAuth(auth.NewORMUserProvider[models.User]()).")
	}
	if !wiredRoutes {
		fmt.Fprintln(out, "Register the routes in routes/web.go:")
		fmt.Fprintf(out, "    appauth.RegisterRoutes(r) // appauth \"%s/app/http/auth\"\n", module)
	}
	if usersExisted {
		fmt.Fprintln(out, "Your users table was already there: \"Remember me\" needs a nullable remember_token column on it.")
	}
	fmt.Fprintln(out, "Then run the migrations - go run . migrate - and open /register.")
	return nil
}

// existingUser finds a User model the application already has.
func existingUser(base string) (structInfo, bool, error) {
	structs, err := declaredStructs(filepath.Join(base, "app", "models"))
	if err != nil {
		return structInfo{}, false, fmt.Errorf("make:auth: reading app/models: %w", err)
	}
	for _, s := range structs {
		if s.Name == "User" {
			return s, true, nil
		}
	}
	return structInfo{}, false, nil
}

// hasMigration reports whether database/migrations holds a migration of
// the given name, made at any time.
func hasMigration(base, name string) bool {
	matches, _ := filepath.Glob(filepath.Join(base, "database", "migrations", "*_"+name+".go"))
	return len(matches) > 0
}

// wireAuthProvider adds WithAuth(auth.NewORMUserProvider[models.User]())
// to bootstrap/app.go's builder chain, before WithRouting. It reports
// whether the file is wired, leaving it untouched when it cannot tell
// where the call goes.
func wireAuthProvider(out io.Writer, base, module string) bool {
	path := filepath.Join(base, "bootstrap", "app.go")
	source, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	text := string(source)
	if strings.Contains(text, "WithAuth(") {
		return true
	}
	at := strings.Index(text, "WithRouting(")
	if at < 0 {
		return false
	}

	text, auth, err := ensureImport(text, "github.com/genesysflow/go-genesys/auth", "genesysauth")
	if err != nil {
		return false
	}
	text, models, err := ensureImport(text, module+"/app/models", "models")
	if err != nil {
		return false
	}
	at = strings.Index(text, "WithRouting(")
	text = text[:at] + "WithAuth(" + auth + ".NewORMUserProvider[" + models + ".User]()).\n" + text[at:]

	return writeGoFile(out, base, path, text)
}

// webRoutes finds the routes/web.go function routes are added in.
var webRoutes = regexp.MustCompile(`func Web\((\w+) \*http\.Router\) \{\n`)

// wireAuthRoutes registers the scaffolded routes at the top of
// routes/web.go's Web function.
func wireAuthRoutes(out io.Writer, base, module string) bool {
	path := filepath.Join(base, "routes", "web.go")
	source, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	text := string(source)
	if strings.Contains(text, ".RegisterRoutes(") {
		return true
	}
	if webRoutes.FindStringIndex(text) == nil {
		return false
	}

	text, auth, err := ensureImport(text, module+"/app/http/auth", "appauth")
	if err != nil {
		return false
	}
	match := webRoutes.FindStringSubmatchIndex(text)
	router := text[match[2]:match[3]]
	text = text[:match[1]] +
		"\t// Login, registration, logout and password resets: make:auth's\n" +
		"\t// controller, wired in app/http/auth/wiring.go.\n" +
		"\t" + auth + ".RegisterRoutes(" + router + ")\n\n" +
		text[match[1]:]

	return writeGoFile(out, base, path, text)
}

// writeGoFile formats and writes an edited Go file. An edit that does
// not format is not written: the file stays as it was.
func writeGoFile(out io.Writer, base, path, text string) bool {
	formatted, err := format.Source([]byte(text))
	if err != nil {
		return false
	}
	if err := os.WriteFile(path, formatted, 0o644); err != nil {
		return false
	}
	fmt.Fprintln(out, "✓ Updated: "+relativeToBase(base, path))
	return true
}

// importLine matches one import spec: an optional name, then the path.
var importLine = regexp.MustCompile(`^\s*(?:([\w.]+)\s+)?"([^"]+)"\s*$`)

// ensureImport makes sure a Go file imports path, returning the edited
// source and the name to refer to the package by. A package already
// imported is used under its name; a new one is imported as name.
func ensureImport(source, path, name string) (string, string, error) {
	start := strings.Index(source, "import (\n")
	if start < 0 {
		// A single-line import becomes a block.
		single := regexp.MustCompile(`(?m)^import ((?:[\w.]+ )?"[^"]+")\n`)
		loc := single.FindStringSubmatchIndex(source)
		if loc == nil {
			return "", "", errors.New("no import declaration")
		}
		source = source[:loc[0]] + "import (\n\t" + source[loc[2]:loc[3]] + "\n)\n" + source[loc[1]:]
		start = strings.Index(source, "import (\n")
	}
	end := strings.Index(source[start:], "\n)")
	if end < 0 {
		return "", "", errors.New("unterminated import block")
	}
	end += start

	// The new import joins the group of its kind - the application's own
	// packages, or the framework's - so gofmt keeps the groups apart.
	group := func(p string) bool { return strings.HasPrefix(p, frameworkModule) }
	at, grouped := end, false
	taken := map[string]bool{}
	offset := start + len("import (\n")
	for _, line := range strings.SplitAfter(source[offset:end], "\n") {
		content := strings.TrimSuffix(line, "\n")
		lineEnd := offset + len(content) // before the line's newline
		offset += len(line)
		m := importLine.FindStringSubmatch(content)
		if m == nil {
			continue
		}
		local := m[1]
		if local == "" {
			local = m[2][strings.LastIndex(m[2], "/")+1:]
		}
		if m[2] == path {
			return source, local, nil
		}
		taken[local] = true
		if group(m[2]) == group(path) {
			at, grouped = lineEnd, true
		}
	}
	if taken[name] {
		return "", "", fmt.Errorf("%s is already imported as something else", name)
	}
	spec := "\t" + name + ` "` + path + `"`
	if path[strings.LastIndex(path, "/")+1:] == name {
		spec = "\t\"" + path + "\""
	}
	if !grouped {
		// No import of its kind yet: it starts a group of its own.
		spec = "\n" + spec
	}
	return source[:at] + "\n" + spec + source[at:], name, nil
}

// frameworkModule is the framework's module path, which a new import is
// grouped by.
const frameworkModule = "github.com/genesysflow/go-genesys"

// exists reports whether a path is already taken.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
