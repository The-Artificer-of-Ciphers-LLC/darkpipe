# Moving an existing Stalwart install to DarkPipe's Stalwart 1.x image

This page is for people who already run DarkPipe with the `stalwart` profile and have mail in it. New installs and Maddy or Postfix+Dovecot installs can skip it.

## Do you need it?

| You ran | Where your Stalwart data is | What to do |
|---------|-----------------------------|------------|
| DarkPipe v1.1.3 to v1.2.1, `stalwart` profile | Anonymous Docker volumes on the `stalwart` container (`/etc/stalwart` and `/var/lib/stalwart`), not in `mail-data` | Follow the steps below |
| DarkPipe v1.0.0 to v1.1.2, `stalwart` profile | Probably nowhere | See [Older releases](#older-releases) |
| Maddy or Postfix+Dovecot | Unchanged | Nothing |

DarkPipe v1.1.3 to v1.2.1 started the upstream `stalwartlabs/stalwart:latest` image, which is Stalwart 1.x. Stalwart 1.x ignored DarkPipe's `config.toml` and ran with its own defaults, keeping its settings and mail in anonymous volumes. The current image keeps everything in the `mail-data` volume, so the old data has to be copied across once.

To check what you have, run this from the `home-device` directory before you upgrade:

```zsh
docker container inspect stalwart --format '{{.Config.Image}}'
docker container inspect stalwart --format '{{range .Mounts}}{{.Destination}} -> {{.Name}}{{"\n"}}{{end}}'
```

If the image is `stalwartlabs/stalwart:latest` and `/var/lib/stalwart` points at a long random volume name, you need the steps below.

## The short version

It is a one-shot move on one machine: stop the old server, back it up, dump it with Stalwart's own export, upgrade, load the dump, rebuild the search index. Expect a few minutes of mail downtime. Mail that arrives meanwhile waits in the cloud relay's queue and is delivered once Stalwart is back.

[`home-device/stalwart/migrate-from-upstream.sh`](../home-device/stalwart/migrate-from-upstream.sh) does each step. Run everything from the `home-device` directory.

> The script only stops and reads the old container, and it refuses to load into a `mail-data` volume that already holds data, so the old volumes and the backup stay as they were if anything goes wrong. These steps were tested by moving a plain `stalwartlabs/stalwart:v1.2` (1.2.4) install with mail and a custom folder into DarkPipe's image; the mail, folders and search came across.

### 1. Back up and dump the old server (before upgrading)

```zsh
cd ~/darkpipe/home-device
./stalwart/migrate-from-upstream.sh export ~/stalwart-migration
```

This stops the `stalwart` container, then writes to `~/stalwart-migration`:

- `volumes.tar.gz`: a raw copy of both old volumes, your fallback if anything goes wrong.
- `dump/`: Stalwart's export of every account, message, folder, calendar, contact and setting.
- `source-image.txt`: the exact image the old server ran.

It uses the old container's own image, so the dump comes from the same Stalwart version that wrote the data.

### 2. Upgrade DarkPipe without starting Stalwart

```zsh
git pull
docker compose --profile stalwart build stalwart
```

Don't run `docker compose up` yet: the new Stalwart must not start before the dump is loaded.

### 3. Load the dump

```zsh
./stalwart/migrate-from-upstream.sh import ~/stalwart-migration
```

This loads `dump/` into the empty `mail-data` volume. If `mail-data` already holds data, for example because the new Stalwart started once, the script stops without changing anything. See [If mail-data is not empty](#if-mail-data-is-not-empty).

### 4. Start the stack and rebuild the search index

```zsh
docker compose --profile stalwart --profile snappymail up -d
./stalwart/migrate-from-upstream.sh reindex
```

On first start, DarkPipe applies its own settings on top of the imported ones: the listeners, the relay route through the cloud relay, the Rspamd milter, console logging, and the admin account from `ADMIN_EMAIL` and `ADMIN_PASSWORD`. If the admin account already existed, its password becomes `ADMIN_PASSWORD`. Accounts, passwords, folders and mail come from the dump, so mail clients keep working with their saved passwords. `reindex` asks for the admin email and password, unless `ADMIN_EMAIL` and `ADMIN_PASSWORD` are already set.

### 5. Check, then clean up

Sign in to webmail or a mail client and check a few folders and a search. Once everything looks right, remove the old container's volumes and the backup:

```zsh
docker volume ls -qf dangling=true     # the old /var/lib/stalwart volume is among these
docker volume rm <old-volume-name>
rm -r ~/stalwart-migration
```

## If you already upgraded

If you upgraded before exporting, the `stalwart` container now runs DarkPipe's image and `export` refuses to run. The old data is still on disk: Docker keeps an anonymous volume until you remove it.

List the volumes that aren't attached to any container, with the first few files in each:

```zsh
for v in ${(f)"$(docker volume ls -qf dangling=true)"}; do
  print -- "== $v"
  docker run --rm -v "$v":/v:ro --entrypoint ls stalwartlabs/stalwart:v1.2 -A /v | head -5
done
```

The old `/var/lib/stalwart` volume usually holds a `data` directory. The old `/etc/stalwart` volume holds `config.json`, and may still be attached to the new `stalwart` container, because Compose carries an anonymous volume over to the replacement container. Find it with:

```zsh
docker container inspect stalwart --format '{{range .Mounts}}{{.Destination}} -> {{.Name}}{{"\n"}}{{end}}'
```

Then stop Stalwart and dump the old volumes by hand. Put your two volume names in place of `<etc-volume>` and `<data-volume>`:

```zsh
docker compose stop stalwart
mkdir -p ~/stalwart-migration/dump
docker run --rm --user 0 \
  -v <etc-volume>:/etc/stalwart:ro -v <data-volume>:/var/lib/stalwart \
  -v ~/stalwart-migration/dump:/export \
  --entrypoint /usr/local/bin/stalwart stalwartlabs/stalwart:v1.2 \
  --config /etc/stalwart/config.json --export /export
```

Before you do, back up the data volume with `tar`, as the `export` step does. Then empty `mail-data` as described below, and continue at step 3.

## If mail-data is not empty

The new Stalwart writes a fresh data store into `mail-data` the first time it starts. If nobody has used it yet, remove it and run `import` again:

```zsh
docker compose stop stalwart
docker compose rm -f stalwart
docker volume ls | grep mail-data      # note the full name, such as home-device_mail-data
docker volume rm home-device_mail-data
./stalwart/migrate-from-upstream.sh import ~/stalwart-migration
```

Only do this if no mail has arrived in the new Stalwart since it started: removing the volume deletes it.

## Older releases

As far as the release files show, the `stalwart` profile could not start in DarkPipe v1.0.0 to v1.1.2. The compose file named the image tag `stalwartlabs/stalwart:0.15.4`, which doesn't exist on Docker Hub (the real tag is `v0.15.4`). The image built by `darkpipe-setup` started `/usr/local/bin/stalwart-mail`, which the base image doesn't have. If you got Stalwart 0.15 running some other way, it is a major-version upgrade: follow [Stalwart's migration guide](https://stalw.art/docs/management/migration) to move to 1.x first, then use the steps above.

## Notes

- The affected releases ran Stalwart 1.2, so use `stalwartlabs/stalwart:v1.2` to dump their volumes, as above. DarkPipe now pins `stalwartlabs/stalwart:v1.3`. Loading a 1.2.4 dump into 1.3.2 worked in testing, but Stalwart doesn't promise that a dump from one version loads in another, so keep the backup until you've checked your mail.
- The dump leaves out the search index, which is why step 4 rebuilds it. Search fills in within a minute or two on a small install.
- Listeners that the old install had beyond DarkPipe's four (for example POP3 on 995 or ManageSieve on 4190) stay in Stalwart's settings. Compose doesn't publish those ports, so they can't be reached from outside the Docker network. Remove them in the web admin if you don't want them.
- Nothing in these steps deletes the old volumes or the backup. Cleanup is up to you.
