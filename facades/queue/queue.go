// Package queue provides a static facade for dispatching jobs.
package queue

import (
	"errors"
	"sync"
	"time"

	basequeue "github.com/genesysflow/go-genesys/queue"
)

var (
	instance *basequeue.Manager
	mu       sync.RWMutex
)

// SetInstance sets the queue manager instance.
// This is called during application bootstrap.
func SetInstance(manager *basequeue.Manager) {
	mu.Lock()
	defer mu.Unlock()
	instance = manager
}

// GetInstance returns the queue manager instance.
func GetInstance() *basequeue.Manager {
	mu.RLock()
	defer mu.RUnlock()
	return instance
}

// errNotInitialised is what the facade answers before the
// QueueServiceProvider has installed a manager.
var errNotInitialised = errors.New("queue: facade not initialised - register the QueueServiceProvider")

// resolve returns a queue connection by name, or why there is none.
func resolve(name ...string) (basequeue.Queue, error) {
	mu.RLock()
	manager := instance
	mu.RUnlock()
	if manager == nil {
		return nil, errNotInitialised
	}
	return manager.Connection(name...)
}

// Connection returns a queue connection by name (default when omitted).
// It has no error to return, so a connection that does not exist panics;
// the Dispatch functions return the error instead.
func Connection(name ...string) basequeue.Queue {
	conn, err := resolve(name...)
	if err != nil {
		panic(err)
	}
	return conn
}

// Dispatch pushes a job onto the default queue connection. A default
// connection that cannot be resolved is returned as the error.
func Dispatch(job basequeue.Job) error {
	conn, err := resolve()
	if err != nil {
		return err
	}
	return conn.Push(job)
}

// DispatchLater pushes a job to run after the given delay.
func DispatchLater(delay time.Duration, job basequeue.Job) error {
	conn, err := resolve()
	if err != nil {
		return err
	}
	return conn.Later(delay, job)
}

// DispatchOn dispatches a job onto a named queue of the default
// connection - Laravel's onQueue:
//
//	queue.DispatchOn("high", &SendAlert{})
func DispatchOn(queueName string, job basequeue.Job) error {
	conn, err := resolve()
	if err != nil {
		return err
	}
	return basequeue.PushOn(conn, queueName, job)
}

// DispatchLaterOn dispatches a delayed job onto a named queue of the
// default connection.
func DispatchLaterOn(queueName string, delay time.Duration, job basequeue.Job) error {
	conn, err := resolve()
	if err != nil {
		return err
	}
	return basequeue.LaterOn(conn, queueName, delay, job)
}
