package providers

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/genesysflow/go-genesys/container"
	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/database"
	facadequeue "github.com/genesysflow/go-genesys/facades/queue"
	"github.com/genesysflow/go-genesys/queue"
)

// QueueServiceProvider registers the queue services.
//
// Configuration (config/queue.yaml):
//
//	default: sync
//	connections:
//	  sync:
//	    driver: sync
//	  database:
//	    driver: database
//	    table: jobs
//	    failed_table: failed_jobs
//	    queue: default
type QueueServiceProvider struct {
	BaseProvider

	manager *queue.Manager
}

// Register registers the queue services.
func (p *QueueServiceProvider) Register(app contracts.Application) error {
	p.app = app

	manager := queue.NewManager()
	p.manager = manager
	app.InstanceType(manager)
	app.BindValue("queue", manager)
	facadequeue.SetInstance(manager)

	return nil
}

// queueDrivers are the drivers a queue connection may name.
var queueDrivers = []string{"sync", "memory", "database", "redis"}

// Boot wires configured queue connections.
//
// No config/queue.yaml at all means the sync driver, as in Laravel. A
// queue.yaml that is there but wrong - a misspelt default: key, a default
// naming a connection that does not exist, a connection with an unknown
// driver - stops the boot: each would otherwise run every job inline in
// the process that dispatched it, or panic on the first dispatch. Nothing
// here opens a connection; a database or redis connection is still made
// when first used.
func (p *QueueServiceProvider) Boot(app contracts.Application) error {
	cfg := app.GetConfig()

	section, configured := cfg.Get("queue").(map[string]any)
	if !configured {
		// No section: perhaps a flat configuration (tests), else nothing.
		if def := cfg.GetString("queue.default"); def != "" {
			p.manager.SetDefaultConnection(def)
		}
		connections, _ := cfg.Get("queue.connections").(map[string]any)
		return p.registerConnections(app, connections)
	}

	var problems []error
	connections := map[string]any{}
	if raw, present := section["connections"]; present && raw != nil {
		var ok bool
		if connections, ok = raw.(map[string]any); !ok {
			problems = append(problems, fmt.Errorf("queue: queue.connections must be a section of named connections, got %T", raw))
		}
	}
	if err := p.registerConnections(app, connections); err != nil {
		problems = append(problems, err)
	}

	def, _ := section["default"].(string)
	switch {
	case def == "":
		keys := make([]string, 0, len(section))
		for key := range section {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		problems = append(problems, fmt.Errorf(
			"queue: config/queue.yaml sets no default connection (default: is missing or empty; the file has %s) - "+
				"without one every job would run inline, in the process that dispatched it",
			strings.Join(keys, ", ")))
	case connections[def] == nil && def != "sync" && def != "memory":
		names := make([]string, 0, len(connections))
		for name := range connections {
			names = append(names, name)
		}
		sort.Strings(names)
		problems = append(problems, fmt.Errorf(
			"queue: queue.default names connection %q, which is not configured (connections: %s; sync and memory need no configuration)",
			def, strings.Join(names, ", ")))
	default:
		p.manager.SetDefaultConnection(def)
	}

	return errors.Join(problems...)
}

// registerConnections registers each configured connection, reporting
// every one that cannot be built.
func (p *QueueServiceProvider) registerConnections(app contracts.Application, connections map[string]any) error {
	names := make([]string, 0, len(connections))
	for name := range connections {
		names = append(names, name)
	}
	sort.Strings(names)

	var problems []error
	for _, name := range names {
		raw := connections[name]
		details, ok := raw.(map[string]any)
		if !ok {
			problems = append(problems, fmt.Errorf("queue: queue connection %q must be a section with a driver:, got %T", name, raw))
			continue
		}
		driver, _ := details["driver"].(string)

		switch driver {
		case "sync":
			p.manager.Register(name, queue.NewSyncQueue())
		case "memory":
			p.manager.Register(name, queue.NewMemoryQueue())
		case "database":
			dbCfg := queue.DatabaseQueueConfig{}
			if table, ok := details["table"].(string); ok {
				dbCfg.Table = table
			}
			if failed, ok := details["failed_table"].(string); ok {
				dbCfg.FailedTable = failed
			}
			if queueName, ok := details["queue"].(string); ok {
				dbCfg.Queue = queueName
			}
			dbConnection, _ := details["connection"].(string)

			p.manager.RegisterLazy(name, func() (queue.Queue, error) {
				dbManager, err := container.Resolve[*database.Manager](app)
				if err != nil {
					return nil, fmt.Errorf("queue: database driver requires the DatabaseServiceProvider: %w", err)
				}
				conn := dbManager.Connection(dbConnection)
				if connErr := conn.Error(); connErr != nil {
					return nil, fmt.Errorf("queue: database connection %q not available: %w", dbConnection, connErr)
				}
				return queue.NewDatabaseQueue(conn.Driver(), conn, dbCfg), nil
			})
		case "redis":
			redisCfg := queue.RedisConfig{}
			if addr, ok := details["addr"].(string); ok {
				redisCfg.Addr = addr
			}
			if password, ok := details["password"].(string); ok {
				redisCfg.Password = password
			}
			if db, ok := details["db"].(int); ok {
				redisCfg.DB = db
			}
			if prefix, ok := details["prefix"].(string); ok {
				redisCfg.Prefix = prefix
			}
			p.manager.Register(name, queue.NewRedisQueue(redisCfg))
		case "":
			problems = append(problems, fmt.Errorf("queue: queue connection %q has no driver: (one of %s)",
				name, strings.Join(queueDrivers, ", ")))
		default:
			problems = append(problems, fmt.Errorf("queue: queue connection %q has unknown driver %q (one of %s)",
				name, driver, strings.Join(queueDrivers, ", ")))
		}
	}
	return errors.Join(problems...)
}

// Provides returns the services this provider registers.
func (p *QueueServiceProvider) Provides() []string {
	return []string{
		"queue",
	}
}
