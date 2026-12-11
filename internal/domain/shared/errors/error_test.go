package errors

import (
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDomainErrorWrapDoesNotMutateSentinel(t *testing.T) {
	sentinel := NewDomainError("test", "TEST_ERR", "test failure", nil)

	var wg sync.WaitGroup
	for i := range 32 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cause := errors.New("cause")
			wrapped := sentinel.Wrap(cause)
			require.ErrorIs(t, wrapped, sentinel)
			require.ErrorIs(t, wrapped, cause)
			_ = idx
		}(i)
	}
	wg.Wait()

	require.Nil(t, sentinel.Unwrap())
}
