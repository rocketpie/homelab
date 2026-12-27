# Agentic Playbook Development

Use a dedicated `-agent` host to develop and test install playbooks without
touching production hosts or updating DNS from the Agent environment.

## Workflow

1. **Create an `-agent` host.**
   Provision a dedicated test host such as `gateway-agent` (or
   `dockerhost-agent` for Docker host work). Give it its own single WireGuard
   client profile and one `network.vpn.lan` address. Do not configure multiple
   VPN profiles on the same host.

2. **Develop against the `-agent` host.**
   Switch to the Agent environment and run the install playbook against the
   `-agent` host, iterating until the result is satisfactory. The Agent
   environment cannot update DNS, so rely on static records managed from PROD
   for the agent host's `.vpn.lan` name.

3. **Install the regular host in PROD.**
   Once the playbook works, switch to the PROD environment and run the same
   playbook against the regular production host and its single prod WireGuard
   client profile.

The `-agent` host is disposable test infrastructure; production hosts stay on
one fixed VPN profile and do not switch between environments.
