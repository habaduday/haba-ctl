package sshx

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
)

// uploadTempPattern is the name pattern of the temporary file the remote
// command writes to. mktemp replaces the trailing X characters, so several
// uploads to one directory cannot clash.
const uploadTempPattern = ".habapa-upload.XXXXXX"

// Upload writes the content to dest on the server with the given owner, in
// "user:group" form, and permission bits. The content is streamed to the
// standard input of one remote command, which writes it to a temporary file
// in the destination directory, checks that the file has exactly the
// expected size and only then sets owner and mode and renames it over the
// destination. When anything fails, the temporary file is removed and no
// file is left at the destination.
func (c *Client) Upload(ctx context.Context, content io.Reader, size int64, dest, owner string, mode os.FileMode) error {
	dir := path.Dir(dest)
	octal := fmt.Sprintf("%04o", mode)

	script := fmt.Sprintf(
		"mkdir -p %[1]s && tmp=$(mktemp %[2]s) && cat > \"$tmp\" && [ \"$(wc -c < \"$tmp\")\" -eq %[3]d ] && chown %[4]s \"$tmp\" && chmod %[5]s \"$tmp\" && mv -f \"$tmp\" %[6]s || { rm -f \"$tmp\"; exit 1; }",
		shellQuote(dir),
		shellQuote(path.Join(dir, uploadTempPattern)),
		size,
		shellQuote(owner),
		octal,
		shellQuote(dest),
	)

	// Like every command, the script runs as root: directly or through sudo.
	// sudo passes the standard input through to cat.
	command := buildCommand(c.user, []string{"sh", "-c", script})

	output, ended, err := c.exec(ctx, command, content)
	if err != nil {
		return fmt.Errorf("failed to upload to %s: %w", dest, err)
	}

	if runErr := reportError(output, ended); runErr != nil {
		if isSudoRefusal(c.user, output) {
			return fmt.Errorf("%w: %s", ErrRootAccessRequired, output)
		}

		return fmt.Errorf("failed to upload to %s: %w", dest, runErr)
	}

	return nil
}
