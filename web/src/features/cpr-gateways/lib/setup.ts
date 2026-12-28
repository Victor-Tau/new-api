/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { z } from 'zod'

const port = z
  .string()
  .regex(/^[1-9]\d{0,4}$/)
  .refine((value) => Number(value) <= 65535)
const privateIP = z.ipv4().refine((value) => {
  const [a, b] = value.split('.').map(Number)
  return (
    a === 10 ||
    (a === 172 && b >= 16 && b <= 31) ||
    (a === 192 && b === 168) ||
    (a === 100 && b >= 64 && b <= 127)
  )
})

// Only validated tokens are interpolated into the two shell contexts and JSON.
export const setupSchema = z
  .object({
    alias: z.string().regex(/^[a-z0-9][a-z0-9-]{0,48}$/),
    ip: privateIP,
    origin: z
      .string()
      .max(253)
      .regex(/^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/),
    sshPort: port,
    gatewayPort: port,
    upstreamPort: port,
  })
  .refine(
    (v) =>
      v.origin !== `${v.alias}.cpr.internal` &&
      new Set([v.sshPort, v.gatewayPort, '443']).size === 3,
    { path: ['gatewayPort'] }
  )

export type Setup = z.infer<typeof setupSchema>

export function prepareCommand(input: Setup): string {
  const { alias, ip, origin, sshPort, gatewayPort, upstreamPort } =
    setupSchema.parse(input)
  const host = `${alias}.cpr.internal`
  const known = sshPort === '22' ? ip : `[${ip}]:${sshPort}`
  return String.raw`sudo -v && bash <<'CPR_SETUP'
set -euo pipefail
umask 077
sudo -n true
uid=$(sudo -n docker exec new-api id -u)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
cd "$work"
remote() {
  ssh -T -oBatchMode=yes -oStrictHostKeyChecking=yes -oForwardAgent=no -oClearAllForwardings=yes -- ${alias} sudo -n "$@"
}
sudo -n test ! -e /etc/new-api/cpr-ssh/${alias}.key
sudo -n test ! -e /etc/new-api/cpr/${alias}
sudo -n python3 -I - <<'PREFLIGHT'
import json, pathlib, fcntl
base = pathlib.Path('/etc/new-api')
for folder in (base, base/'cpr', base/'cpr-ssh'):
    if folder.is_symlink() or (folder.exists() and (folder.stat().st_uid or folder.stat().st_mode & 0o022)):
        raise SystemExit('Check directory ownership and permissions')
profile = base/'cpr/profiles.json'
config = base/'cpr-ssh/config'
if profile.exists() and '${alias}' in json.loads(profile.read_text())['profiles']:
    raise SystemExit('Duplicate profile')
if config.exists() and (config.stat().st_size > 65000 or any(
    line.lower().split()[:2] == ['host','${alias}'] for line in config.read_text().splitlines()
)):
    raise SystemExit('Duplicate alias or inventory full')
PREFLIGHT
test -r /etc/ssl/certs/ca-certificates.crt
remote bash -se <<'CHECK' > host.pub
test "$(uname -sm)" = "Linux x86_64"
test ! -e /etc/cpr-transfer
test ! -e /home/cpr-deploy
if getent group cpr-deploy >/dev/null; then echo "Group already exists" >&2; exit 1; fi
if id cpr-deploy >/dev/null 2>&1; then echo 'cpr-deploy already exists' >&2; exit 1; fi
ip -o -4 addr show | awk '{print $4}' | cut -d/ -f1 | grep -Fxq '${ip}'
command -v openssl loginctl systemctl >/dev/null
cat /etc/ssh/ssh_host_ed25519_key.pub
CHECK
grep -Eq '^ssh-ed25519 [A-Za-z0-9+/=]+( |$)' host.pub
awk 'NR==1 {print "${known}", $1, $2}' host.pub > known_hosts
ssh-keygen -q -t ed25519 -N '' -f deploy
openssl req -new -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1825 -subj /CN=${alias}-ca -addext basicConstraints=critical,CA:TRUE -keyout ca.key -out ca.pem
openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj /CN=${alias}-client -keyout client.key -out client.csr
printf '%s\n' 'basicConstraints=critical,CA:FALSE' 'extendedKeyUsage=clientAuth' > client.ext
printf '%s\n' 'basicConstraints=critical,CA:FALSE' 'extendedKeyUsage=serverAuth' 'subjectAltName=DNS:${host}' > server.ext
sign() {
  openssl x509 -req -in "$1.csr" -CA ca.pem -CAkey ca.key -CAcreateserial -days 365 -extfile "$1.ext" -out "$1.pem"
}
sign client
remote bash -se <<'SERVER' > server.csr
umask 077
mkdir /etc/cpr-transfer
cd /etc/cpr-transfer
openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj /CN=${host} -keyout server.key
SERVER
sign server
cat >transfer.json <<'JSON'
{
  "listen":"${ip}:${gatewayPort}", "transfer_host":"${host}:${gatewayPort}",
  "origin":"http://127.0.0.1:${upstreamPort}", "origin_host":"${origin}",
  "client_ca":"/etc/cpr-transfer/ca.pem", "allowed_peer_cert":"/etc/cpr-transfer/client.pem",
  "server_cert":"/etc/cpr-transfer/server.pem", "server_key":"/etc/cpr-transfer/server.key",
  "snapshot_bytes":0, "private_ws":true, "chat":true
}
JSON
tar cf - ca.pem server.pem client.pem transfer.json deploy.pub | remote tar --no-same-owner -C /etc/cpr-transfer -xf -
remote bash -se <<'INSTALL'
cd /etc/cpr-transfer
openssl verify -CAfile ca.pem server.pem client.pem
useradd --create-home --user-group --shell /bin/bash cpr-deploy
install -d -m700 -o cpr-deploy -g cpr-deploy /home/cpr-deploy/.ssh
sed 's/^/restrict /' deploy.pub > authorized_keys
install -m600 -o cpr-deploy -g cpr-deploy authorized_keys /home/cpr-deploy/.ssh/authorized_keys
chown root:cpr-deploy . server.key *.pem transfer.json
chmod 750 .
chmod 640 server.key *.pem transfer.json
loginctl enable-linger cpr-deploy
systemctl start "user@$(id -u cpr-deploy).service"
INSTALL
cat ca.pem /etc/ssl/certs/ca-certificates.crt > trust.pem
sudo -n python3 -I - "$uid" <<'LOCAL'
import json, os, pathlib, sys, tempfile, fcntl
P = pathlib.Path
os.umask(0o066)
uid = int(sys.argv[1])
ssh, tls = P('/etc/new-api/cpr-ssh'), P('/etc/new-api/cpr')
for path in (ssh,tls):
    path.mkdir(mode=0o711, parents=True, exist_ok=True)
    if path.stat().st_uid != 0 or path.is_symlink(): sys.exit('Check directory ownership')
lock = open('/etc/new-api/.cpr-lock','a')
fcntl.flock(lock,fcntl.LOCK_EX)
config, known, profiles = ssh/'config', ssh/'known_hosts', tls/'profiles.json'
def read(file):
    return file.read_text() if file.exists() else ''
data = json.loads(read(profiles) or '{"profiles":{}}')
name = '${alias}'
dest = tls/name
hosts = read(config)
if name in data['profiles'] or any(line.lower().split()[:2] == ['host',name] for line in hosts.splitlines()) or dest.exists() or (ssh/(name+'.key')).exists():
    sys.exit('Duplicate gateway')
hosts += """
Host ${alias}
    HostName ${ip}
    User cpr-deploy
    Port ${sshPort}
    IdentityFile /etc/new-api/cpr-ssh/${alias}.key
"""
if len(hosts.encode()) > 65536: sys.exit('SSH inventory full')
dest.mkdir(mode=0o711)
def save(path, text):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
        f.write(text.encode())
        os.fchown(f.fileno(),uid,-1)
    os.replace(f.name,path)
for file in ('client.key','client.pem','trust.pem'):
    save(dest/file, read(P(file)))
data['profiles'][name] = dict(origin='https://${origin}',origin_dial='${ip}:443',
    transfer='https://${host}:${gatewayPort}',transfer_dial='${ip}:${gatewayPort}',
    ca_file=str(dest/'trust.pem'),cert_file=str(dest/'client.pem'),key_file=str(dest/'client.key'),allow_cache=False)
save(ssh/(name+'.key'),read(P('deploy')))
save(known, read(known)+'\n'+read(P('known_hosts')))
save(profiles, json.dumps(data,indent=2))
save(config,hosts)
LOCAL
ssh -F /dev/null -oBatchMode=yes -oStrictHostKeyChecking=yes -oGlobalKnownHostsFile=/dev/null -oUserKnownHostsFile="$work/known_hosts" -oIdentitiesOnly=yes -i deploy -p ${sshPort} cpr-deploy@${ip} 'test -r /etc/cpr-transfer/transfer.json && systemctl --user show-environment >/dev/null'
CPR_SETUP`
}

export const mountCommand = String.raw`sudo bash <<'CPR_MOUNT'
set -euo pipefail
test "$(docker compose ps -q new-api)" = "$(docker inspect -f '{{.Id}}' new-api)"
test -f /etc/new-api/cpr-ssh/config
test -f /etc/new-api/cpr/profiles.json
for file in compose.override.y*ml docker-compose.override.y*ml; do
  if test -e "$file"; then echo "Merge mounts into $file manually" >&2; exit 1; fi
done
if docker exec new-api printenv CPR_TRANSFER_PROFILES_FILE; then
  echo 'Check existing CPR mounts before continuing' >&2
  exit 1
fi
set -C
umask 022
uid=$(docker exec new-api id -u)
gid=$(docker exec new-api id -g)
extra=''
if ! docker exec new-api id -un >/dev/null 2>&1; then
  { docker exec new-api cat /etc/passwd
    echo "newapi-cpr:x:$uid:$gid::/data:/usr/sbin/nologin"
  } > /etc/new-api/cpr-passwd
  extra='      - /etc/new-api/cpr-passwd:/etc/passwd:ro'
fi
cat >compose.override.yaml <<YAML
services:
  new-api:
    environment:
      CPR_TRANSFER_PROFILES_FILE: /etc/new-api/cpr/profiles.json
    volumes:
      - /etc/new-api/cpr-ssh:/etc/new-api/cpr-ssh:ro
      - /etc/new-api/cpr:/etc/new-api/cpr:ro
$extra
YAML
docker compose config --quiet
docker compose up -d --no-deps --pull never new-api
docker exec new-api id -un
docker exec new-api test -r /etc/new-api/cpr-ssh/config
docker exec new-api test -r /etc/new-api/cpr/profiles.json
CPR_MOUNT`
