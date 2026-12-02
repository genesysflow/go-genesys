// Package settings holds the application's configuration as types: each
// struct is read from a config/*.yaml section when the application
// starts, so a missing or malformed value stops the boot instead of
// turning into "" or 0 where it is used.
package settings

// App is config/app.yaml.
type App struct {
	Name string `config:"name,required"`
	Env  string `config:"env" default:"production"`
	// URL is where the application is reached from outside, for links
	// sent by mail.
	URL   string `config:"url,required"`
	Debug bool   `config:"debug"`
}
