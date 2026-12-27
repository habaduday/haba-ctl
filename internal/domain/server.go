package domain

// Server is one entry in the local server list that habapm keeps. It holds
// everything needed to connect to the server and to its installed agent.
type Server struct {
	// Name is the unique name the server is addressed by.
	Name string `json:"name"`
	// Address is the host name or IP address of the server.
	Address string `json:"address"`
	// Port is the SSH port on the server.
	Port int `json:"port"`
	// User is the user habapm authenticates as over SSH.
	User string `json:"user"`
	// KeyPath is the path of the SSH private key used for authentication.
	KeyPath string `json:"key_path"`
	// PinnedKey is the server's host key as an OpenSSH authorized-key line.
	// It is empty until the host key has been pinned.
	PinnedKey string `json:"pinned_key,omitempty"`
	// Token is the agent API token generated on the first deployment.
	Token string `json:"token,omitempty"`
}
