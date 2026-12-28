package deploy

// unitText is the systemd unit of the agent service, exactly as it is
// written to /etc/systemd/system/habapa.service. It deliberately sets no
// sandboxing: the agent installs packages and changes network configuration,
// so it needs the real file system and the ability to gain privileges
// through the programs it runs.
const UnitText = `[Unit]
Description=Haba process agent
After=network.target

[Service]
Type=simple
EnvironmentFile=/etc/habapa/agent.env
ExecStart=/usr/local/bin/habapa
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
`
