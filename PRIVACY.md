# Privacy

BackTrackarr is self-hosted software. It runs on your own server, and the
people who run that server are the only ones who hold its data. The project
has no website that collects anything, no accounts, and no analytics.

## Google Drive

If you connect Google Drive, BackTrackarr uses your own Google Cloud client
and asks Google only for the `drive.file` permission. That lets it see and
change only the files it creates itself; it cannot read anything else in
your Drive.

It uses that permission for one thing: uploading its own backups, which are
encrypted on your server before they leave it, making the folders that hold
them, moving its own backups when you change that folder, and deleting its
older backups so only the number you choose are kept. The sign-in it receives from
Google stays in your server's encrypted database and is used for nothing
else. Disconnect at any time from Security, Encryption and backups, or
remove access in your Google Account under Security, Third-party apps.

## Other services

BackTrackarr talks only to the services you connect yourself, such as Plex,
Sonarr, Radarr, Trakt, Simkl, TMDB or Discord, and only to do what you set it
up to do. Nothing is sent to the people who make BackTrackarr.

## Questions

Open an issue at https://github.com/DrSeussFreak/BackTrackarr/issues.
