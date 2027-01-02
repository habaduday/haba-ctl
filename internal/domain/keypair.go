package domain

// KeyStore keeps the SSH key pair of habapm itself. The pair is generated
// the first time the public key is read and reused afterwards; an existing
// private key file is never replaced.
type KeyStore interface {
	// Path returns the path of the file that holds the private key.
	Path() string
	// PublicKeyLine returns the public key as one line in the format of an
	// authorized_keys entry. The first call generates the key pair.
	PublicKeyLine() (string, error)
}
