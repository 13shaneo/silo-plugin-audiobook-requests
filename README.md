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

1. Download the zip for your machine: `amd64` for Intel and AMD, `arm64` for ARM. It is under **Artifacts** on the newest run of the **Build** workflow. GitHub wraps the files in a second zip, so unpack that one first.
2. As an administrator in Silo, open **Integrations > Plugins > Catalog**. Under **Install from a file**, at the bottom, choose the zip and then press **Upload**.
3. Switch to the **Installed** tab, because the catalog doesn't list uploaded plugins. Open **Audiobook Requests** and fill in its settings. **Check connection** tests them.

| Setting | Value |
| --- | --- |
| Chaptarr address | Chaptarr as Silo's container reaches it, such as `http://192.168.1.10:8789`. `localhost` would mean Silo's own container. |
| Chaptarr API key | In Chaptarr, under **Settings > General**. |
| Silo address | Leave it empty, unless Silo listens on another port than 8080 in its container. |
| Silo API key | Create it on Silo's **API Keys** page for an administrator account whose profiles have no PIN or content limits. |
| Audible store | The country whose store people search. |

Chaptarr needs a default root folder for audiobooks with a quality and a metadata profile, an indexer (Prowlarr can add them), and a download client. Its audiobook folder must also be a folder of an audiobook library in Silo.

## How it works

| Package | What it does |
| --- | --- |
| `internal/requests` | The requests, the decisions and the steps after approval. It knows nothing about web pages. |
| `internal/chaptarr` | Adds books to Chaptarr and reads their progress. Another downloader can take its place through the `Downloader` interface. |
| `internal/audible` | Searches Audible's catalog. |
| `internal/silo` | Looks for a book in Silo's library. |
| `internal/web` | The page and the calls it makes. |

Requests are kept in the storage that Silo gives each plugin. Silo runs the plugin's task every minute to send approved books and check downloads. If Chaptarr can't be reached, the plugin tries again for several hours before it asks an administrator to look.

## Develop

You need Go, `make`, `jq` and `zip`.

```sh
make test
make package               # dist/silo-plugin-audiobook-requests-linux-amd64.zip
make package GOARCH=arm64
```

To release a version, change `version` in `manifest.json` and push to `main`.
