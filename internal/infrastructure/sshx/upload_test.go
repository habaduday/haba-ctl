package sshx_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx/sshxtest"
)

// currentOwner returns the owner string of the user the tests run as, so
// that a local chown on the test server needs no root privileges.
func currentOwner() string {
	return fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
}

// skipIfRoot skips the test when it runs as root, with the given reason.
func skipIfRoot(t *testing.T, reason string) {
	t.Helper()

	if os.Geteuid() == 0 {
		t.Skip(reason)
	}
}

// assertUploadedFile asserts that the file at dest holds exactly content,
// has the mode 0644 and belongs to the user the tests run as.
func assertUploadedFile(t *testing.T, dest string, content []byte) {
	t.Helper()

	got, readErr := os.ReadFile(dest)
	require.NoError(t, readErr)
	assert.Equal(t, content, got)

	info, statErr := os.Stat(dest)
	require.NoError(t, statErr)
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm())
	uid := info.Sys().(*syscall.Stat_t).Uid
	gid := info.Sys().(*syscall.Stat_t).Gid
	assert.Equal(t, uint32(os.Getuid()), uid)
	assert.Equal(t, uint32(os.Getgid()), gid)
}

// errReader is a reader that fails with a fixed error.
type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

// chunkedReader reads from src in chunks of at most size bytes and sleeps
// after every chunk, so that a large transfer to the test server is slow
// enough to be interrupted in the middle.
type chunkedReader struct {
	src   io.Reader
	size  int
	delay time.Duration
}

func (r *chunkedReader) Read(p []byte) (int, error) {
	if len(p) > r.size {
		p = p[:r.size]
	}
	n, err := r.src.Read(p)
	time.Sleep(r.delay)

	return n, err
}

func TestClient_Upload_WritesTheContentWithOwnerAndMode(t *testing.T) {
	t.Parallel()

	t.Run("when_the_content_is_complete_then_the_file_has_the_content_owner_and_mode", func(t *testing.T) {
		t.Parallel()

		// Given
		client := connectTest(t, sshxtest.New(t, nil), "root")
		dest := filepath.Join(t.TempDir(), "uploaded")
		content := []byte("the agent binary bytes")

		// When
		err := client.Upload(context.Background(), bytes.NewReader(content), int64(len(content)), dest, currentOwner(), 0o644)

		// Then
		require.NoError(t, err)
		assertUploadedFile(t, dest, content)
	})

	t.Run("when_the_user_is_not_root_then_the_script_is_raised_with_sudo_and_the_file_is_written", func(t *testing.T) {
		t.Parallel()

		// Given
		var seen string
		s := sshxtest.New(t, sudoSession(&seen))
		client := connectTest(t, s, "deploy")
		dest := filepath.Join(t.TempDir(), "uploaded")
		content := []byte("the raised agent bytes")

		// When
		err := client.Upload(context.Background(), bytes.NewReader(content), int64(len(content)), dest, currentOwner(), 0o644)

		// Then
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(seen, privilegePrefix), "the script must be prefixed with the privilege prefix")
		assertUploadedFile(t, dest, content)
	})
}

func TestClient_Upload_LeavesNoFileBehindOnFailure(t *testing.T) {
	t.Parallel()

	t.Run("when_the_stream_ends_early_then_no_file_is_left_at_the_destination", func(t *testing.T) {
		t.Parallel()

		// Given
		client := connectTest(t, sshxtest.New(t, nil), "root")
		dir := t.TempDir()
		dest := filepath.Join(dir, "uploaded")

		// When
		err := client.Upload(context.Background(), strings.NewReader("short"), 10, dest, currentOwner(), 0o644)

		// Then
		require.Error(t, err)
		_, statErr := os.Stat(dest)
		assert.True(t, os.IsNotExist(statErr), "no file must be left at the destination")

		entries, listErr := os.ReadDir(dir)
		require.NoError(t, listErr)
		assert.Empty(t, entries, "the temporary file must be removed")
	})

	t.Run("when_the_chown_fails_then_no_file_is_left_at_the_destination", func(t *testing.T) {
		t.Parallel()

		// Given
		// The upload runs as the user the tests run as, and root may chown to
		// any owner, so on a root run the chown succeeds and no error comes.
		skipIfRoot(t, "root may chown to any owner, so the upload succeeds")
		client := connectTest(t, sshxtest.New(t, nil), "root")
		dir := t.TempDir()
		dest := filepath.Join(dir, "uploaded")
		content := []byte("complete content")

		// When
		err := client.Upload(context.Background(), bytes.NewReader(content), int64(len(content)), dest, "root:root", 0o644)

		// Then
		require.Error(t, err)
		_, statErr := os.Stat(dest)
		assert.True(t, os.IsNotExist(statErr))

		entries, listErr := os.ReadDir(dir)
		require.NoError(t, listErr)
		assert.Empty(t, entries)
	})
}

func TestClient_Upload_ReportsUploadFailures(t *testing.T) {
	t.Parallel()

	t.Run("when_the_remote_command_fails_early_then_its_error_is_reported", func(t *testing.T) {
		t.Parallel()

		// Given a session that reports the failure to stderr, exits with 1 and
		// never reads its input, and a content too large to fit the channel
		// window, so that the upload is still sending when the command ends
		s := sshxtest.New(t, func(_ context.Context, _, _ string, _ io.Reader, _, stderr io.Writer) sshxtest.Result {
			_, _ = stderr.Write([]byte("mktemp: failed to create file via template '.habapa-upload.XXXXXX': Permission denied"))

			return sshxtest.Result{Status: 1}
		})
		client := connectTest(t, s, "root")
		dest := filepath.Join(t.TempDir(), "uploaded")
		content := bytes.Repeat([]byte("a"), 4*1024*1024)

		// When
		err := client.Upload(context.Background(), bytes.NewReader(content), int64(len(content)), dest, currentOwner(), 0o644)

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "status 1")
		assert.ErrorContains(t, err, "Permission denied")
		assert.NotContains(t, err.Error(), "failed to read the content")
	})

	t.Run("when_the_content_cannot_be_read_then_the_read_error_is_reported", func(t *testing.T) {
		t.Parallel()

		// Given
		client := connectTest(t, sshxtest.New(t, nil), "root")
		dest := filepath.Join(t.TempDir(), "uploaded")
		readErr := errors.New("the source broke")
		content := io.MultiReader(strings.NewReader("few bytes"), errReader{readErr})

		// When
		err := client.Upload(context.Background(), content, 100, dest, currentOwner(), 0o644)

		// Then
		require.Error(t, err)
		assert.ErrorIs(t, err, readErr)
		assert.ErrorContains(t, err, "failed to read the content to upload")
	})

	t.Run("when_the_context_is_already_canceled_then_the_upload_is_canceled", func(t *testing.T) {
		t.Parallel()

		// Given
		client := connectTest(t, sshxtest.New(t, nil), "root")
		dest := filepath.Join(t.TempDir(), "uploaded")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		// When
		err := client.Upload(ctx, bytes.NewReader([]byte("data")), 4, dest, currentOwner(), 0o644)

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "canceled")
	})
}

func TestClient_Upload_WhenContextCanceledDuringUpload_ThenTheUploadStops(t *testing.T) {
	t.Parallel()

	// Given a server whose command reads 32 KiB and sleeps 50 ms per chunk,
	// so that the 8 MiB content needs about 13 s, and a context canceled
	// after 300 ms
	dir := t.TempDir()
	dest := filepath.Join(dir, "uploaded")
	content := bytes.Repeat([]byte("a"), 8*1024*1024)
	s := sshxtest.New(t, func(ctx context.Context, user, command string, stdin io.Reader, stdout, stderr io.Writer) sshxtest.Result {
		return sshxtest.ExecSession(ctx, user, command, &chunkedReader{src: stdin, size: 32 * 1024, delay: 50 * time.Millisecond}, stdout, stderr)
	})
	client := connectTest(t, s, "root")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	// When
	start := time.Now()
	err := client.Upload(ctx, bytes.NewReader(content), int64(len(content)), dest, currentOwner(), 0o644)
	elapsed := time.Since(start)

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "canceled")
	assert.Less(t, elapsed, 5*time.Second, "the upload must stop without sending everything")

	// The remote command removes its temporary file shortly after the
	// upload stopped sending.
	assert.Eventually(t, func() bool {
		entries, listErr := os.ReadDir(dir)

		return listErr == nil && len(entries) == 0
	}, 2*time.Second, 20*time.Millisecond, "no file must be left at the destination")
	_, statErr := os.Stat(dest)
	assert.True(t, os.IsNotExist(statErr), "no file must be left at the destination")
}
