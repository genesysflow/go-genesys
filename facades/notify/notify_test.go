package notify_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/facades/notify"
	"github.com/genesysflow/go-genesys/mail"
	"github.com/genesysflow/go-genesys/notifications"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type user struct{ Email string }

func (u *user) RouteNotificationFor(channel string) any {
	if channel == "mail" {
		return u.Email
	}
	return nil
}

type welcome struct{ Name string }

func (w *welcome) Via(notifications.Notifiable) []string { return []string{"mail"} }
func (w *welcome) ToMail(notifications.Notifiable) *mail.Message {
	return mail.NewMessage().Subject("Welcome").Text("Hi " + w.Name)
}

// notify.Fake records what notify.Send - and the manager behind it,
// however it is reached - would have delivered, and restores delivery
// when the test ends.
func TestFakeRecordsBehindTheFacade(t *testing.T) {
	mailer := mail.NewArrayMailer(mail.Config{FromAddress: "app@example.com"})
	manager := notifications.New(notifications.WithMailer(mailer))
	notify.SetInstance(manager)
	t.Cleanup(func() { notify.SetInstance(nil) })

	t.Run("faked", func(t *testing.T) {
		sent := notify.Fake(t)
		require.NoError(t, notify.Send(&user{Email: "a@example.com"}, &welcome{Name: "Ada"}))
		// The same manager, resolved from the container rather than the
		// facade, records as well.
		require.NoError(t, manager.Send(&user{Email: "b@example.com"}, &welcome{Name: "Bob"}))
		notifications.RegisterQueued[welcome]()
		require.NoError(t, notify.SendQueued(queue.NewSyncQueue(), &user{Email: "c@example.com"}, &welcome{Name: "Cy"}))

		sent.AssertSentCount(t, 3)
		sent.AssertSentTo(t, "a@example.com")
		notifications.AssertSent[welcome](t, sent, func(w *welcome) bool { return w.Name == "Cy" })
		mailer.AssertNothingSent(t)
	})

	// The fake ended with the subtest.
	require.NoError(t, notify.Send(&user{Email: "d@example.com"}, &welcome{Name: "Di"}))
	mailer.AssertSentCount(t, 1)
}

// With no manager installed - a unit test without an application - the
// facade still fakes, and leaves nothing behind.
func TestFakeWithoutAManager(t *testing.T) {
	notify.SetInstance(nil)
	t.Run("faked", func(t *testing.T) {
		sent := notify.Fake(t)
		require.NoError(t, notify.Send(&user{Email: "a@example.com"}, &welcome{}))
		sent.AssertSentCount(t, 1)
	})
	assert.Nil(t, notify.GetInstance())
}

// Code that only sends takes a notifications.Sender; a test hands it the
// Fake directly.
func TestFakeIsASender(t *testing.T) {
	var sender notifications.Sender = notifications.NewFake()
	require.NoError(t, sender.Send(&user{Email: "a@example.com"}, &welcome{}))
}
