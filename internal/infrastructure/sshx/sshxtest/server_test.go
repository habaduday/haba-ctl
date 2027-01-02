package sshxtest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"

	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx/sshxtest"
)

// dialAuth connects to the server as the user with the given authentication
// method and closes the connection when the test ends. A nil error means the
// server accepted the method.
func dialAuth(t *testing.T, s *sshxtest.Server, user string, method gossh.AuthMethod) error {
	t.Helper()

	config := &gossh.ClientConfig{
		User:            user,
		Auth:            []gossh.AuthMethod{method},
		HostKeyCallback: gossh.FixedHostKey(s.HostKey()),
	}

	client, err := gossh.Dial("tcp", s.Addr(), config)
	if err == nil {
		t.Cleanup(func() { _ = client.Close() })
	}

	return err
}

func TestServer_PasswordAuthentication(t *testing.T) {
	t.Parallel()

	t.Run("when_the_server_sets_the_password_method_then_a_client_connects_with_the_password", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil, sshxtest.WithPassword("root", "secret"))

		// When
		err := dialAuth(t, s, "root", gossh.Password("secret"))

		// Then
		require.NoError(t, err)
	})

	t.Run("when_the_server_sets_only_keyboard_interactive_then_a_client_connects_through_it", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil, sshxtest.WithKeyboardInteractive("root", "secret"))
		interactive := gossh.KeyboardInteractive(func(_, _ string, _ []string, _ []bool) ([]string, error) {
			return []string{"secret"}, nil
		})

		// When
		err := dialAuth(t, s, "root", interactive)

		// Then
		require.NoError(t, err)
	})

	t.Run("when_the_server_sets_both_methods_then_a_client_connects_through_either", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil,
			sshxtest.WithPassword("root", "secret"),
			sshxtest.WithKeyboardInteractive("root", "secret"))

		// When
		byPassword := dialAuth(t, s, "root", gossh.Password("secret"))
		interactive := gossh.KeyboardInteractive(func(_, _ string, _ []string, _ []bool) ([]string, error) {
			return []string{"secret"}, nil
		})
		byInteractive := dialAuth(t, s, "root", interactive)

		// Then
		require.NoError(t, byPassword)
		require.NoError(t, byInteractive)
	})

	t.Run("when_the_password_is_wrong_then_the_server_refuses_it", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil, sshxtest.WithPassword("root", "secret"))

		// When
		err := dialAuth(t, s, "root", gossh.Password("wrong"))

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "unable to authenticate")
		assert.Equal(t, 1, s.PasswordSubmissions(), "the server checked the password once")
	})
}
