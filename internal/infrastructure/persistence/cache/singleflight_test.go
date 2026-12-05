package cache

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

func TestSingleflightCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var group SFGroup[string]
		leader, cancelLeader := context.WithCancel(t.Context())
		defer cancelLeader()
		leaderDone := make(chan error, 1)
		go func() {
			_, err := group.Do(leader, "same", func() (string, error) {
				<-leader.Done()
				return "", leader.Err()
			})
			leaderDone <- err
		}()
		synctest.Wait()
		waiter, cancelWaiter := context.WithCancel(t.Context())
		defer cancelWaiter()
		waiterDone := make(chan error, 1)
		go func() {
			_, err := group.Do(waiter, "same", func() (string, error) {
				return "", errors.New("waiter ran while the first load was active")
			})
			waiterDone <- err
		}()
		var live sync.WaitGroup
		var value string
		var err error
		live.Go(func() {
			value, err = group.Do(
				t.Context(),
				"same",
				func() (string, error) { return "fresh", nil },
			)
		})
		synctest.Wait()
		cancelWaiter()
		require.ErrorIs(t, <-waiterDone, context.Canceled)
		cancelLeader()
		require.ErrorIs(t, <-leaderDone, context.Canceled)
		live.Wait()
		require.NoError(t, err)
		require.Equal(t, "fresh", value)
	})
}

func TestSingleflightPanicReachesRequest(t *testing.T) {
	var group SFGroup[string]
	require.PanicsWithValue(t, "load failed", func() {
		_, _ = group.Do(
			t.Context(),
			"key",
			func() (string, error) { panic("load failed") },
		)
	})
}
