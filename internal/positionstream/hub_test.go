package positionstream

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	positions "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/positions"
)

func TestSubscribersAndFinish(t *testing.T) {
	hub := New(2)
	id := uuid.New()

	a, closeA := hub.Subscribe(id)
	defer closeA()

	b, closeB := hub.Subscribe(id)
	defer closeB()

	other, closeOther := hub.Subscribe(uuid.New())
	defer closeOther()

	hub.Publish(positions.Position{TripID: id, ID: 7})
	require.Equal(t, int64(7), (<-a.Updates).ID)
	require.Equal(t, int64(7), (<-b.Updates).ID)

	select {
	case <-other.Updates:
		require.FailNow(t, "different trip received position")
	default:
	}

	hub.Finish(id)

	select {
	case <-a.Done:
	default:
		require.FailNow(t, "first subscriber still active")
	}

	select {
	case <-b.Done:
	default:
		require.FailNow(t, "second subscriber still active")
	}

	require.NoError(t, hub.Err(a))

	select {
	case <-other.Done:
		require.FailNow(t, "unrelated stream closed")
	default:
	}
}

func TestSlowSubscriberDoesNotBlockOthers(t *testing.T) {
	hub := New(1)
	id := uuid.New()

	slow, stopSlow := hub.Subscribe(id)
	defer stopSlow()

	fast, stopFast := hub.Subscribe(id)
	defer stopFast()

	hub.Publish(positions.Position{TripID: id, ID: 1})
	<-fast.Updates
	hub.Publish(positions.Position{TripID: id, ID: 2})
	require.Equal(t, int64(2), (<-fast.Updates).ID)
	<-slow.Done
	require.ErrorIs(t, hub.Err(slow), ErrSlow)
	hub.Close()
	<-fast.Done
	require.ErrorIs(t, hub.Err(fast), ErrStopped)
	late, _ := hub.Subscribe(id)
	<-late.Done
	require.ErrorIs(t, hub.Err(late), ErrStopped)
}
