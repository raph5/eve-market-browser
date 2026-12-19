# Installation

Procedure for a Debian 12 x86-64 server. The application lives in `/opt/emb`
and runs as the `emb` user. Run the commands as root.

```
/opt/emb
├── start.sh          application entrypoint
├── emb.service       systemd service of the application
├── emb.env           secrets, you create it at step 4
├── data/             esi-store.db, static-store/ and victoriametrics/
├── logs/             esi-store.log and website.log
├── esi-store/        go binary that downloads and stores the market data
├── website/          remix server (index.js) and client files
├── static-store/     scripts that build data/static-store
├── victoriametrics/  metrics config and systemd service
├── grafana/          dashboard
└── nginx/            403 and 503 error pages
```

## First install

**1. Dependencies**

Debian 12 ships Node 18, which is end-of-life. Install Node 22 from NodeSource
or any other way that puts `node` in `/usr/bin` or `/usr/local/bin`.

```bash
apt install curl jq unzip python3 sudo rsync
curl -fsSL https://deb.nodesource.com/setup_22.x | bash -
apt install nodejs
```

**2. User**

```bash
adduser --system --group --home /opt/emb emb
```

**3. Files**

Extract the archive as the `emb` user. If you extract it as root, `data` will
belong to root and the application will not be able to write its database.

```bash
sudo -u emb tar -xzf - -C /opt/emb < emb.tar.gz
```

**4. Secrets**

```bash
install -m 600 /dev/null /opt/emb/emb.env
editor /opt/emb/emb.env
```

```
SSO_CLIENT_ID=
SSO_CLIENT_SECRET=
SSO_REFRESH_TOKEN=
```

You can also set `PORT` there. The default is 3000.

**5. Static data**

Download the EVE static data. The website does not work without it.

```bash
sudo -u emb EMB_STATIC_STORE=/opt/emb/data/static-store /opt/emb/static-store/build.sh
```

This operation might take a few minutes.

**6. Service**

```bash
cp /opt/emb/emb.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now emb
```

Check that it runs with `systemctl status emb` and `curl -I localhost:3000/about`.

**7. Static data updates**

The website only reads the static data when it starts. To update it every day,
add this line with `crontab -e`:

```
0 8 * * * sudo -u emb EMB_STATIC_STORE=/opt/emb/data/static-store /opt/emb/static-store/build.sh; systemctl restart emb
```

## Metrics (optional)

VictoriaMetrics has its own service, so that it can't take the website down.

```bash
cd /opt/emb/victoriametrics
curl -fL https://github.com/VictoriaMetrics/VictoriaMetrics/releases/download/v1.114.0/victoria-metrics-linux-amd64-v1.114.0.tar.gz | sudo -u emb tar -xzf -
cp victoria.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now victoria
```

In Grafana, add a Prometheus data source with the URL `http://localhost:8428`,
import `grafana/main-dashboard.json`, then select this data source in the
panels.
