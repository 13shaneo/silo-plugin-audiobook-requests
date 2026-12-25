# Audiobook Requests for Silo

A [Silo](https://github.com/Silo-Server/silo-server) plugin that lets people search for and request audiobooks without leaving Silo.

1. Someone searches Audible's catalog on the **Audiobook Requests** page in Silo's menu and presses **Request**.
2. An administrator approves or declines the request on the same page.
3. Approved books go to [Chaptarr](https://github.com/Chaptarr/chaptarr), which finds and downloads them with your own indexers and download client.
4. Everyone sees where their requests stand. **Ready to listen** means that the book is in Silo's library.

## Limits

- The page works in a browser. Silo's phone and TV apps don't show plugin pages.
- Silo can't notify people from a plugin, so they check the page.
- Chaptarr decides which release it downloads, so the narrator can differ from the one that was requested.
- The plugin finds a book in Silo by its title and author. If Silo lists a book under another title, press **Mark as ready**.

## Install

1. As an administrator in Silo, open **Integrations > Plugins > Catalog**. Under **Repositories**, at the bottom, choose **Add repository** and enter any name and this address:

   ```
   https://github.com/13shaneo/silo-plugin-audiobook-requests/releases/latest/download/catalog.json
   ```

2. Find **Audiobook Requests** in the catalog and install it.
3. Switch to the **Installed** tab, open **Audiobook Requests** and fill in its settings. **Check connection** tests them.

| Setting | Value |
| --- | --- |
| Chaptarr address | Chaptarr as Silo's container reaches it, such as `http://192.168.1.10:8789`. `localhost` would mean Silo's own container. |
| Chaptarr API key | In Chaptarr, under **Settings > General**. |
| Silo address | Leave it empty, unless Silo listens on another port than 8080 in its container. |
| Silo API key | Create it on Silo's **API Keys** page for an administrator account whose profiles have no PIN or content limits. |
| Audible store | The country whose store people search. |

Chaptarr needs a default root folder for audiobooks with a quality and a metadata profile, an indexer (Prowlarr can add them), and a download client. Its audiobook folder must also be a folder of an audiobook library in Silo.

### Switch from an uploaded copy

Silo never updates a plugin that was uploaded from a file, and its catalog page offers no button to replace one. Uninstalling it would delete its settings and requests. After you add the repository, this replaces the uploaded copy and keeps both. Run it in a terminal on a Mac or Linux, with Silo's address and the newest version from the [releases](https://github.com/13shaneo/silo-plugin-audiobook-requests/releases). It asks for a Silo API key of an administrator and shows nothing while you paste it.

```sh
SILO=http://192.168.1.10:8080
VERSION=0.2.0
printf 'Silo API key: '; read -rs KEY; echo
REPO=$(curl -s -H "Authorization: Bearer $KEY" "$SILO/api/v2/admin/plugins/repositories?limit=100" | sed -n 's/.*"id":"\([0-9]*\)","url":"[^"]*13shaneo[^"]*".*/\1/p')
curl -s -X POST -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' -d "{\"repository_id\":\"$REPO\",\"plugin_id\":\"13shaneo.audiobook-requests\",\"version\":\"$VERSION\"}" "$SILO/api/v2/admin/plugins/installations"
```

## How it works

| Package | What it does |
| --- | --- |
| `internal/requests` | The requests, the decisions and the steps after approval. It knows nothing about web pages. |
| `internal/chaptarr` | Adds books to Chaptarr and reads their progress. Another downloader can take its place through the `Downloader` interface. |
| `internal/audible` | Searches Audible's catalog. |
| `internal/silo` | Looks for a book in Silo's library. |
| `internal/web` | The page and the calls it makes. |

Requests are kept in the storage that Silo gives each plugin. Silo runs the plugin's task every minute to send approved books and check downloads. If Chaptarr can't be reached, the plugin tries again for several hours before it asks an administrator to look.

Chaptarr sometimes lists a book twice, downloads it for one entry and recognizes the files as the other, and then stops at the import. The plugin finishes such an import when title and author match exactly. If an earlier try already put the same file in the audiobook folder, it links that file and takes the download off Chaptarr's queue, but leaves it in the download client. It never overwrites files. Anything else is shown on the request for an administrator.

## Develop

You need Go, `make`, `jq` and `zip`.

```sh
make test
make release    # builds everything into dist/<version>/
```

## Release

Raise `version` in `manifest.json` together with your change and push both to `main`. GitHub tests the code and publishes a release. Without a new version, a push is only tested.

Silo looks for new versions once a day, and when an administrator presses **Check for updates** on the plugins page. Each release also has a zip for **Install from a file**.
