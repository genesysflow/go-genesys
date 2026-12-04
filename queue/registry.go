package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sync"

	"github.com/genesysflow/go-genesys/telemetry"
	"go.opentelemetry.io/otel/propagation"
)

// registry maps job names to factories so queued payloads can be
// deserialized back into concrete job types by workers.
var (
	registryMu sync.RWMutex
	factories  = make(map[string]func() Job)
	typeNames  = make(map[reflect.Type]string)
)

// RegisterJob registers a job factory under an explicit name. Workers must
// register every job type they process before starting.
//
// A `queue:"model"` tag on a field that cannot hold a model panics here,
// when the job is registered, rather than when it is first dispatched.
func RegisterJob(name string, factory func() Job) {
	jobType := reflect.TypeOf(factory())
	if _, err := modelFieldsOf(jobType); err != nil {
		panic(err)
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	factories[name] = factory
	typeNames[jobType] = name
}

// Register registers a job type using its JobName() or reflect-derived name:
//
//	queue.Register[SendEmailJob]()
func Register[T any]() {
	var probe T
	job, ok := any(&probe).(Job)
	if !ok {
		panic(fmt.Sprintf("queue: *%T does not implement queue.Job", probe))
	}
	RegisterJob(nameForJob(job), func() Job {
		var instance T
		return any(&instance).(Job)
	})
}

// RegisterJobType registers the type of a job value, for registering
// several from a list - the application builder's WithJobs:
//
//	queue.RegisterJobType(&jobs.PublishPost{})
//
// Workers decode a payload into a fresh pointer - *PublishPost - whether
// a pointer or a value was registered: a value cannot be decoded into,
// and the pointer has every method the value has.
func RegisterJobType(job Job) {
	if job == nil {
		panic("queue: RegisterJobType needs a job value, as in &jobs.PublishPost{}")
	}
	t := reflect.TypeOf(job)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	RegisterJob(nameForJob(job), func() Job {
		return reflect.New(t).Interface().(Job)
	})
}

// nameForJob resolves the stable name for a job instance: JobName()
// first, then a name given to RegisterJob, then the reflect-derived
// package path.
func nameForJob(job Job) string {
	job, _ = unwrap(job)
	if named, ok := job.(Nameable); ok {
		return named.JobName()
	}
	registryMu.RLock()
	name, ok := typeNames[reflect.TypeOf(job)]
	registryMu.RUnlock()
	if ok {
		return name
	}
	t := reflect.TypeOf(job)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.PkgPath() != "" {
		return t.PkgPath() + "." + t.Name()
	}
	return t.Name()
}

// payload is the serialized envelope stored by queue drivers.
type payload struct {
	Job  string          `json:"job"`
	Data json.RawMessage `json:"data"`
	// Trace is the W3C trace context of the request that dispatched the
	// job, when it was traced. Payloads stored before it existed have
	// none, and decode as before.
	Trace map[string]string `json:"trace,omitempty"`
}

// marshalJob serializes a job with its registered name.
func marshalJob(job Job) (name string, body []byte, err error) {
	job, ctx := unwrap(job)
	name = nameForJob(job)
	data, err := json.Marshal(withoutModels(job))
	if err != nil {
		return "", nil, fmt.Errorf("queue: cannot serialize job %s: %w", name, err)
	}
	if data, err = storeModels(job, data); err != nil {
		return "", nil, err
	}
	envelope := payload{Job: name, Data: data}
	if ctx != nil {
		carrier := propagation.MapCarrier{}
		telemetry.Inject(ctx, carrier)
		if len(carrier) > 0 {
			envelope.Trace = carrier
		}
	}
	body, err = json.Marshal(envelope)
	return name, body, err
}

// unmarshalJob reconstructs a job from a stored payload envelope, loading
// its models under ctx.
func unmarshalJob(ctx context.Context, body []byte) (Job, string, error) {
	job, env, pending, err := decodeEnvelope(body)
	if err != nil {
		return nil, env.Job, err
	}
	if withTimeout, ok := job.(HasTimeout); ok && len(pending) > 0 {
		// A chain link's or batch member's own timeout bounds loading
		// its models, as the worker's does a job's.
		if timeout := withTimeout.Timeout(); timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
	}
	if err := loadJobModels(ctx, env.Job, job, pending); err != nil {
		return nil, env.Job, err
	}
	return job, env.Job, nil
}

// decodeEnvelope reads a stored payload into its job, all but the models
// the job holds by key, which it returns for loadJobModels. It does not
// touch the database.
func decodeEnvelope(body []byte) (Job, payload, []pendingModel, error) {
	var env payload
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, env, nil, fmt.Errorf("queue: corrupt payload: %w", err)
	}
	registryMu.RLock()
	factory, ok := factories[env.Job]
	registryMu.RUnlock()
	if !ok {
		return nil, env, nil, fmt.Errorf("queue: job %q is not registered - list it in WithJobs(...) in bootstrap/app.go (or call queue.Register or queue.RegisterJobType) so the worker can rebuild it", env.Job)
	}
	job := factory()
	if len(env.Data) == 0 {
		return job, env, nil, nil
	}
	pending, err := decodeModels(job, env.Data)
	if err != nil {
		return nil, env, nil, fmt.Errorf("queue: cannot deserialize job %q: %w", env.Job, err)
	}
	return job, env, pending, nil
}

// loadJobModels loads the models decodeEnvelope left, naming the job in
// the error.
func loadJobModels(ctx context.Context, name string, job Job, pending []pendingModel) error {
	if len(pending) == 0 {
		return nil
	}
	if err := loadModels(ctx, job, pending); err != nil {
		return fmt.Errorf("queue: job %q: %w", name, err)
	}
	return nil
}
