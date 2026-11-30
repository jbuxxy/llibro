# Security

## Reporting a vulnerability

Please report security problems privately through GitHub: **Security → Report a vulnerability** on this repository. Don't open a public issue for them.

Include the version (`docker exec llibro /llibro version`, or the bottom of the side menu when signed in as an admin), what an attacker could do, and how to reproduce it. You'll get a reply within a week; fixes ship in the next release, and you're credited in its notes unless you'd rather not be.

Only the latest release is supported.

## Running Llibro safely

- **Put it behind HTTPS** (a reverse proxy) when it's reachable from outside your network, and set `PUBLIC_URL` to the `https://` address.
- **Finish setup before exposing it, or set `PLEX_SERVER_ID`.** The first sign-in becomes the admin; with `PLEX_SERVER_ID` set, only that Plex server's owner can be first.
- **Keep `/config` private and backed up.** It holds the database and, unless you set `LLIBRO_SECRET_KEY`, the key that encrypts stored passwords and API keys.
- **Treat the API key like a password.** It opens the recommendations feed; make a new one in Settings → General (Make a New Key) if it leaks.
