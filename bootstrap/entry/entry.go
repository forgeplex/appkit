// Package entry is the execution boundary used by generated mains. It has no
// storage or event driver dependencies. The generator chooses the adapter.
package entry

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/bootstrap/internal/launch"
	"github.com/forgeplex/appkit/config"
)

// Flags are the common process arguments parsed once by Main.
type Flags launch.Flags

// Program is assembled at generation time, never from a user-supplied plugin.
type Program func(context.Context, Flags) error

// Main owns argument parsing and reports startup errors to stderr.
func Main(p Program) {
	launch.Main(func(ctx context.Context, f launch.Flags) error { return p(ctx, Flags(f)) })
}

// Deps contains only the resources available to a driver-free module.
type Deps struct {
	Log    *slog.Logger
	Config config.Options
}

// HTTP assembles an HTTP program without a pool, migrator or event bus.
// A migration request for this target fails rather than succeeding silently.
func HTTP(name string, assemble func(Deps) ([]appkit.Module, []appkit.Option, error)) Program {
	return func(ctx context.Context, flags Flags) error {
		if name == "" || assemble == nil {
			return fmt.Errorf("entry: missing service or assembly")
		}
		if flags.MigrateOnly {
			return fmt.Errorf("entry: %s 无数据库，不能执行 -migrate", name)
		}
		cfg := config.Options{EnvPrefix: strings.ToUpper(name), Files: []string{flags.ConfigFile}, Optional: true}
		base, err := config.Load[settings](cfg)
		if err != nil {
			return fmt.Errorf("%s: 加载配置: %w", name, err)
		}
		opts := launch.Settings{Service: name, Addr: cmp.Or(base.Addr, ":8080"), Env: cmp.Or(base.Env, "dev"), Level: base.Log.Level, Format: base.Log.Format, Pprof: base.Debug.Pprof}
		return launch.Run(ctx, opts, launch.Flags(flags), cfg, launch.SecurityOptions{}, func(log *slog.Logger, serve func([]appkit.Module, ...appkit.Option) error) error {
			if flags.Minimal {
				return serve(nil, appkit.DisableMigrations())
			}
			modules, extra, err := assemble(Deps{Log: log, Config: cfg})
			if err != nil {
				return err
			}
			return serve(modules, append(extra, appkit.DisableMigrations())...)
		})
	}
}

type settings struct {
	Addr string `koanf:"addr"`
	Env  string `koanf:"env" validate:"omitempty,oneof=dev staging prod"`
	Log  struct {
		Level  string `koanf:"level" validate:"omitempty,oneof=debug info warn error"`
		Format string `koanf:"format" validate:"omitempty,oneof=json text"`
	} `koanf:"log"`
	Debug struct {
		Pprof bool `koanf:"pprof"`
	} `koanf:"debug"`
}
