package queue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/genesysflow/go-genesys/database"
)

// A job field tagged `queue:"model"` holds a model the queue stores by its
// primary key alone and loads afresh before the job runs - Laravel's
// SerializesModels:
//
//	type PublishPost struct {
//	    Post *models.Post `json:"post" queue:"model"`
//	}
//
// The job sees the model as it is when it runs, not as it was when it was
// dispatched, and the payload carries no column a model should keep to
// itself. A model deleted in between fails the job at once, without
// retries: no attempt could succeed. The model is loaded within the job's
// timeout. The field must be a named, exported pointer to a model - not
// an embedded one, whose columns encoding/json would flatten into the
// job; a nil one stays nil.

// modelField is a job field the queue stores by key.
type modelField struct {
	name  string       // its JSON name
	index []int        // its index in the job struct
	model reflect.Type // the model struct it points to
}

var modelFieldCache sync.Map // reflect.Type -> []modelField or error

var jsonMarshaler = reflect.TypeFor[json.Marshaler]()

// modelFieldsOf lists a job type's `queue:"model"` fields, or reports a
// tag on a field that cannot hold a model.
func modelFieldsOf(t reflect.Type) ([]modelField, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil, nil
	}
	if cached, ok := modelFieldCache.Load(t); ok {
		if err, isErr := cached.(error); isErr {
			return nil, err
		}
		return cached.([]modelField), nil
	}

	var fields []modelField
	var err error
	for i := range t.NumField() {
		field := t.Field(i)
		if field.Tag.Get("queue") != "model" {
			if field.Anonymous {
				if promoted := taggedWithin(field.Type, 0); promoted != "" {
					// encoding/json promotes it into the job, where the
					// queue would not see it to replace it with its key.
					err = fmt.Errorf("queue: %s.%s is tagged queue:\"model\" inside the embedded %s; declare it on the job itself", t.Name(), promoted, field.Name)
					break
				}
			}
			continue
		}
		if !field.IsExported() || field.Type.Kind() != reflect.Pointer || field.Type.Elem().Kind() != reflect.Struct {
			err = fmt.Errorf("queue: %s.%s is tagged queue:\"model\" but is not an exported pointer to a model", t.Name(), field.Name)
			break
		}
		if field.Anonymous {
			// encoding/json flattens an embedded struct's columns into the
			// job, where the key could not replace them.
			err = fmt.Errorf("queue: %s embeds %s with queue:\"model\"; give it a field name so the payload holds only its key", t.Name(), field.Name)
			break
		}
		name := field.Name
		if tag := strings.Split(field.Tag.Get("json"), ",")[0]; tag == "-" {
			err = fmt.Errorf("queue: %s.%s is tagged queue:\"model\" but json:\"-\" leaves it out of the payload", t.Name(), field.Name)
			break
		} else if tag != "" {
			name = tag
		}
		fields = append(fields, modelField{name: name, index: field.Index, model: field.Type.Elem()})
	}
	if err == nil && len(fields) > 0 && (t.Implements(jsonMarshaler) || reflect.PointerTo(t).Implements(jsonMarshaler)) {
		// storeModels rewrites the default encoding; a custom one could
		// put the model's columns anywhere.
		err = fmt.Errorf("queue: %s has queue:\"model\" fields and its own MarshalJSON, which could keep the models' columns in the payload; drop one or the other", t.Name())
	}
	if err != nil {
		modelFieldCache.Store(t, err)
		return nil, err
	}
	modelFieldCache.Store(t, fields)
	return fields, nil
}

// taggedWithin names a `queue:"model"` field an embedded struct of type t
// would promote into the job, or returns "".
func taggedWithin(t reflect.Type, depth int) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || depth > 8 {
		return ""
	}
	for i := range t.NumField() {
		field := t.Field(i)
		if field.Tag.Get("queue") == "model" {
			return field.Name
		}
		if field.Anonymous {
			if name := taggedWithin(field.Type, depth+1); name != "" {
				return name
			}
		}
	}
	return ""
}

// storeModels replaces each model in a job's JSON with its primary key.
func storeModels(job Job, data []byte) ([]byte, error) {
	fields, err := modelFieldsOf(reflect.TypeOf(job))
	if err != nil || len(fields) == 0 {
		return data, err
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	value := reflect.Indirect(reflect.ValueOf(job))
	for _, field := range fields {
		model := value.FieldByIndex(field.index)
		if model.IsNil() {
			continue
		}
		key, ok := database.KeyOf(model.Interface())
		if !ok {
			return nil, fmt.Errorf("queue: the %s in %s has no primary key yet; save it before dispatching the job", field.model.Name(), value.Type().Name())
		}
		encoded, err := json.Marshal(key)
		if err != nil {
			return nil, err
		}
		object[field.name] = encoded
	}
	return json.Marshal(object)
}

// errModelMissing marks a job whose model no longer exists: no attempt
// can succeed. errLoadingModel marks one whose model could not be loaded
// this time - the database was unreachable, say - which a later attempt
// may.
var (
	errModelMissing = errors.New("queue: a model the job was dispatched with no longer exists")
	errLoadingModel = errors.New("queue: loading a job's model failed")
)

// pendingModel is a model field decodeModels found a key for, which
// loadModels fills.
type pendingModel struct {
	field modelField
	key   any
}

// decodeModels fills a job from data, all but its `queue:"model"` fields,
// and returns the key each of those is to be loaded by. A field still
// holding the whole model - a payload stored before the field was tagged -
// is loaded afresh by its key too. It does not touch the database.
func decodeModels(job Job, data []byte) ([]pendingModel, error) {
	fields, err := modelFieldsOf(reflect.TypeOf(job))
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 {
		return nil, json.Unmarshal(data, job)
	}

	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	keys := make(map[string]any, len(fields))
	for _, field := range fields {
		raw, ok := object[field.name]
		if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
			continue
		}
		key, err := decodeKey(field.model, raw)
		if err != nil {
			return nil, err
		}
		keys[field.name] = key
		delete(object, field.name)
	}
	rest, err := json.Marshal(object)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(rest, job); err != nil {
		return nil, err
	}

	value := reflect.Indirect(reflect.ValueOf(job))
	var pending []pendingModel
	for _, field := range fields {
		key, stored := keys[field.name]
		if !stored {
			target := value.FieldByIndex(field.index)
			if target.IsNil() {
				continue
			}
			if key, stored = database.KeyOf(target.Interface()); !stored {
				continue
			}
		}
		pending = append(pending, pendingModel{field: field, key: key})
	}
	return pending, nil
}

// decodeKey decodes a stored key into the model's primary key type - a
// []byte key travels as base64, a UUID as its string - so the lookup
// binds what the column holds.
func decodeKey(model reflect.Type, raw json.RawMessage) (any, error) {
	if keyType, ok := database.KeyTypeOf(model); ok {
		key := reflect.New(keyType)
		if err := json.Unmarshal(raw, key.Interface()); err != nil {
			return nil, fmt.Errorf("the %s key %s: %w", model.Name(), raw, err)
		}
		return key.Elem().Interface(), nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var key any
	if err := decoder.Decode(&key); err != nil {
		return nil, err
	}
	if number, ok := key.(json.Number); ok {
		if n, err := number.Int64(); err == nil {
			return n, nil
		}
		return number.String(), nil
	}
	return key, nil
}

// loadModels loads each model decodeModels found a key for, under ctx.
func loadModels(ctx context.Context, job Job, pending []pendingModel) error {
	value := reflect.Indirect(reflect.ValueOf(job))
	for _, p := range pending {
		model, err := database.FindByType(ctx, p.field.model, p.key)
		if errors.Is(err, database.ErrNotFound) {
			return fmt.Errorf("%w: %s %v", errModelMissing, p.field.model.Name(), p.key)
		}
		if err != nil {
			return fmt.Errorf("%w: the %s for %s: %w", errLoadingModel, p.field.model.Name(), value.Type().Name(), err)
		}
		value.FieldByIndex(p.field.index).Set(reflect.ValueOf(model))
	}
	return nil
}
