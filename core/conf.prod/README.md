# Engine configuration for deployed stacks

Templates (`*.conf.tmpl`) for the Asterisk files that differ on a deployed
stack (staging and production on the shared host): credentials, the AMI
allow-list, published SIP/RTP ports, NAT addresses, the security log and
version-free headers (`openspec/changes/prod-readiness/design.md` D2, D3).
They contain no secret.

`scripts/server/render-engine-conf.sh` renders them on the host at every
deploy into `<stack dir>/engine-conf/` (`0640`), substituting only a named
list of variables: non-secret values from `host.env` and `.env`, secrets
from `<stack dir>/secrets/` (generated on first deploy, `0600`). It refuses
to finish when a rendered file still holds `devpassword` or an unrendered
`${`. `deploy/docker-compose.server.yml` bind-mounts each rendered file
read-only over its namesake in `/etc/asterisk`; every other file stays as
baked into the image from `core/conf/` (sorcery, extconfig, extensions,
cel and the Asterisk samples). `modules.conf` is the image's sample load
list plus `require = res_security_log.so` (task 1.5). `/var/log/asterisk`
is the host directory `ASTERISK_LOG_DIR` (host.env), which CrowdSec reads.

Adding a template means adding its bind mount to the server compose file;
`scripts/server/test/compose_test.sh` fails until both match. The dev rig
never uses this directory.
