package queue_test

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/genesysflow/go-genesys/database"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

type queuedPost struct {
	database.Model
	Title  string `db:"title"`
	Secret string `db:"secret" json:"secret"`
}

// publishPost holds its post by key.
type publishPost struct {
	Post    *queuedPost `json:"post" queue:"model"`
	Channel string      `json:"channel"`
}

var (
	publishedMu sync.Mutex
	published   []string
)

func (j *publishPost) Handle() error {
	publishedMu.Lock()
	defer publishedMu.Unlock()
	published = append(published, j.Channel+":"+j.Post.Title)
	return nil
}

func init() { queue.RegisterJobType(&publishPost{}) }

func setupQueuedPosts(t *testing.T) {
	t.Helper()
	manager := database.NewManager(database.Config{
		Default:     "test",
		Connections: map[string]database.ConnectionConfig{"test": {Driver: "sqlite", Database: ":memory:"}},
	})
	previous := database.Default()
	database.SetDefault(manager)
	t.Cleanup(func() {
		database.SetDefault(previous)
		manager.Close()
	})
	_, err := manager.Statement(`CREATE TABLE queued_posts (id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT, secret TEXT, created_at TIMESTAMP, updated_at TIMESTAMP)`)
	require.NoError(t, err)
	publishedMu.Lock()
	published = nil
	publishedMu.Unlock()
}

func payloadOf(t *testing.T, memory *queue.MemoryQueue) map[string]any {
	t.Helper()
	reserved, err := memory.Pop("")
	require.NoError(t, err)
	require.NotNil(t, reserved)
	require.NoError(t, memory.Release(reserved, 0))
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(reserved.Payload, &envelope))
	return envelope.Data
}

// The payload holds the post's key, and the job runs with the post as it
// is when the job runs.
func TestModelFieldsTravelByKey(t *testing.T) {
	setupQueuedPosts(t)
	post := &queuedPost{Title: "Draft", Secret: "s3cret"}
	require.NoError(t, database.Create(post))

	memory := queue.NewMemoryQueue()
	require.NoError(t, memory.Push(&publishPost{Post: post, Channel: "news"}))
	assert.Equal(t, map[string]any{"post": float64(post.ID), "channel": "news"}, payloadOf(t, memory),
		"the model's columns stay out of the payload")

	post.Title = "Published"
	require.NoError(t, database.Update(post))

	require.NoError(t, queue.NewWorker(memory).Drain())
	assert.Equal(t, []string{"news:Published"}, published)
}

// A post deleted before the job runs fails the job at once.
func TestModelFieldsFailAJobWhoseModelIsGone(t *testing.T) {
	setupQueuedPosts(t)
	post := &queuedPost{Title: "Gone soon"}
	require.NoError(t, database.Create(post))

	memory := queue.NewMemoryQueue()
	require.NoError(t, memory.Push(&publishPost{Post: post}))
	require.NoError(t, database.Delete[queuedPost](post.ID))

	var reported []error
	worker := queue.NewWorker(memory)
	worker.Tries = 3
	worker.OnError = func(err error) { reported = append(reported, err) }
	require.NoError(t, worker.Drain())

	failed, err := memory.ListFailed()
	require.NoError(t, err)
	require.Len(t, failed, 1, "failed on the first attempt, not retried")
	assert.Len(t, reported, 1, "one attempt")
	require.NotEmpty(t, reported)
	assert.Contains(t, reported[0].Error(), "no longer exists")
	assert.Empty(t, published)
}

// A payload stored before the field was tagged still holds the whole post;
// it is loaded afresh by its key all the same.
func TestModelFieldsLoadAPayloadHoldingTheWholeModel(t *testing.T) {
	setupQueuedPosts(t)
	post := &queuedPost{Title: "Current"}
	require.NoError(t, database.Create(post))

	stale, err := json.Marshal(map[string]any{
		"job":  "github.com/genesysflow/go-genesys/queue_test.publishPost",
		"data": map[string]any{"post": map[string]any{"id": post.ID, "Title": "Stale"}, "channel": "old"},
	})
	require.NoError(t, err)

	memory := queue.NewMemoryQueue()
	require.NoError(t, memory.Push(&publishPost{Post: post, Channel: "seed"}))
	reserved, err := memory.Pop("")
	require.NoError(t, err)
	reserved.Payload = stale
	require.NoError(t, memory.Release(reserved, 0))

	require.NoError(t, queue.NewWorker(memory).Drain())
	assert.Equal(t, []string{"old:Current"}, published)
}

func TestModelFieldsRefuseAnUnsavedModel(t *testing.T) {
	setupQueuedPosts(t)
	err := queue.NewMemoryQueue().Push(&publishPost{Post: &queuedPost{Title: "Unsaved"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "has no primary key yet")
}

type misTagged struct {
	Post queuedPost `queue:"model"`
}

func (misTagged) Handle() error { return nil }

func TestModelFieldsReportAMisplacedTag(t *testing.T) {
	assert.PanicsWithError(t, `queue: misTagged.Post is tagged queue:"model" but is not an exported pointer to a model`,
		func() { queue.RegisterJobType(&misTagged{}) })
}

// A chain link whose post was deleted fails the chain at once too, though
// the link is decoded inside the chain's handler.
func TestModelFieldsFailAChainLinkWhoseModelIsGone(t *testing.T) {
	setupQueuedPosts(t)
	post := &queuedPost{Title: "Gone soon"}
	require.NoError(t, database.Create(post))

	memory := queue.NewMemoryQueue()
	require.NoError(t, queue.Chain(memory, &publishPost{Post: post, Channel: "news"}))
	require.NoError(t, database.Delete[queuedPost](post.ID))

	attempts := 0
	worker := queue.NewWorker(memory)
	worker.Tries = 3
	worker.OnError = func(error) { attempts++ }
	require.NoError(t, worker.Drain())

	failed, err := memory.ListFailed()
	require.NoError(t, err)
	require.Len(t, failed, 1)
	assert.Equal(t, 1, attempts, "failed on the first attempt, not retried")
	assert.Contains(t, failed[0].Exception, "no longer exists")
}

// QueuedPost is queuedPost under an exported name, to embed.
type QueuedPost = queuedPost

type embedsModel struct {
	*QueuedPost `queue:"model"`
}

func (embedsModel) Handle() error { return nil }

// An embedded model would have its columns flattened into the job, where
// its key could not replace them.
func TestModelFieldsRefuseAnEmbeddedModel(t *testing.T) {
	assert.PanicsWithError(t, `queue: embedsModel embeds QueuedPost with queue:"model"; give it a field name so the payload holds only its key`,
		func() { queue.RegisterJobType(&embedsModel{}) })
}

type customEncoded struct {
	Post *queuedPost `json:"post" queue:"model"`
}

func (customEncoded) Handle() error { return nil }

func (j customEncoded) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{"article": j.Post})
}

// A job encoding itself could put the model anywhere, out of reach of
// the key that is to replace it.
func TestModelFieldsRefuseACustomEncoding(t *testing.T) {
	assert.PanicsWithError(t, `queue: customEncoded has queue:"model" fields and its own MarshalJSON, which could keep the models' columns in the payload; drop one or the other`,
		func() { queue.RegisterJobType(&customEncoded{}) })
}

// envelopeOf holds the post its embedded struct promotes into the job.
type envelopeOf struct {
	Post *queuedPost `json:"post" queue:"model"`
}

type promotesModel struct {
	envelopeOf
}

func (promotesModel) Handle() error { return nil }

// A tag on a field an embedded struct promotes into the job is refused:
// the queue only replaces the job's own fields with keys.
func TestModelFieldsRefuseAPromotedTag(t *testing.T) {
	assert.PanicsWithError(t, `queue: promotesModel.Post is tagged queue:"model" inside the embedded envelopeOf; declare it on the job itself`,
		func() { queue.RegisterJobType(&promotesModel{}) })
}

// blobKeyed has a binary primary key, which travels as base64.
type blobKeyed struct {
	ID    []byte `db:"id"`
	Title string `db:"title"`
}

func (blobKeyed) TableName() string { return "blob_keyed" }

type touchBlob struct {
	Row *blobKeyed `json:"row" queue:"model"`
}

var touchedBlob string

func (j *touchBlob) Handle() error { touchedBlob = j.Row.Title; return nil }

// A key is decoded back into the model's key type, so a binary key finds
// its row.
func TestModelFieldsDecodeTheKeyIntoItsType(t *testing.T) {
	setupQueuedPosts(t)
	_, err := database.Default().Statement(`CREATE TABLE blob_keyed (id BLOB PRIMARY KEY, title TEXT)`)
	require.NoError(t, err)
	_, err = database.Default().Statement(`INSERT INTO blob_keyed (id, title) VALUES (?, ?)`, []byte{0xde, 0xad}, "binary")
	require.NoError(t, err)
	queue.RegisterJobType(&touchBlob{})

	memory := queue.NewMemoryQueue()
	require.NoError(t, memory.Push(&touchBlob{Row: &blobKeyed{ID: []byte{0xde, 0xad}}}))
	var reported []error
	worker := queue.NewWorker(memory)
	worker.OnError = func(err error) { reported = append(reported, err) }
	require.NoError(t, worker.Drain())
	assert.Empty(t, reported)
	assert.Equal(t, "binary", touchedBlob)
}

// Registering a job builds it once.
func TestRegisterJobCallsTheFactoryOnce(t *testing.T) {
	calls := 0
	queue.RegisterJob("counted.job", func() queue.Job { calls++; return &publishPost{} })
	assert.Equal(t, 1, calls)
}

type badJSONName struct {
	//lint:ignore SA5008 a JSON name encoding/json rejects is what this job is for
	Post *queuedPost `json:"po'st" queue:"model"`
}

func (badJSONName) Handle() error { return nil }

// clashingNames encodes Post under Draft, the name Draft has already.
type clashingNames struct {
	Post  *queuedPost `json:"Draft" queue:"model"`
	Draft string
}

func (clashingNames) Handle() error { return nil }

// pointKey is a key that encodes as a JSON object.
type pointKey struct{ X, Y int }

type pointKeyed struct {
	ID pointKey `db:"id"`
}

type objectKeyed struct {
	Row *pointKeyed `json:"row" queue:"model"`
}

func (objectKeyed) Handle() error { return nil }

// What encoding/json would do differently from the queue is refused when
// the job is registered: a name it ignores, a name two fields share, a
// key that reads like a whole model.
func TestModelFieldsRefuseWhatJSONWouldEncodeDifferently(t *testing.T) {
	assert.PanicsWithError(t, `queue: badJSONName.Post is tagged queue:"model" with json name "po'st", which encoding/json does not accept`,
		func() { queue.RegisterJobType(&badJSONName{}) })
	assert.PanicsWithError(t, `queue: clashingNames has more than one field encoded as "Draft", one of them tagged queue:"model"`,
		func() { queue.RegisterJobType(&clashingNames{}) })
	assert.PanicsWithError(t, `queue: objectKeyed.Row is tagged queue:"model" but pointKeyed's key, a queue_test.pointKey, encodes as a JSON object`,
		func() { queue.RegisterJobType(&objectKeyed{}) })
}

// threadedPost points back at itself: encoding it whole never ends.
type threadedPost struct {
	database.Model
	Title  string        `db:"title"`
	Parent *threadedPost `db:"-" json:"parent"`
}

func (threadedPost) TableName() string { return "queued_posts" }

type replyTo struct {
	Post *threadedPost `json:"post" queue:"model"`
}

func (replyTo) Handle() error { return nil }

// Only the key is encoded, so a model JSON could not encode whole -
// a relation that cycles - still dispatches.
func TestModelFieldsEncodeOnlyTheKey(t *testing.T) {
	setupQueuedPosts(t)
	post := &threadedPost{Title: "Loop"}
	require.NoError(t, database.Create(post))
	post.Parent = post

	memory := queue.NewMemoryQueue()
	require.NoError(t, memory.Push(&replyTo{Post: post}))
	assert.Equal(t, map[string]any{"post": float64(post.ID)}, payloadOf(t, memory))
}
