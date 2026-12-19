<h1 align="center">Telegram File Stream Bot</h1>
<p align="center">
  </a>
  <p align="center">
    <a herf="https://github.com/EverythingSuckz/TG-FileStreamBot">
        <img src="https://filestream.bot/logo.svg" height="100" width="100" alt="File Stream Bot Logo">
    </a>
</p>
  <p align="center">
    A Telegram bot to <b>generate direct link</b> for your Telegram files.
    <br />
    << <a href="https://filestream.bot/getting-started">Visit docs</a> |  <a href="https://filestream.bot/support">Support</a> >>
  </p>
</p>




## Upgrade and operation notes

- Old HMAC links stop working unless `ALLOW_LEGACY_LINKS=true`. New links use a random token, and only its SHA-256 hash is stored. `HASH_LENGTH` applies only to legacy links.
- Application state lives in `sessions/fsb.db`. Back up the `sessions` folder together with the bot session files.
- Admin features need `OWNER_IDS` and `ADMIN_ENABLED=true`. If `OWNER_IDS` is empty, streaming still works, but the dashboard and admin commands are disabled and a warning is logged.
- Send `/login` to the bot as an owner or admin to get a one-time dashboard code. Open `/admin` and enter the code. Dashboard sessions expire after 12 hours.
- The API is at `/api/v1`. Automation can use `Authorization: Bearer <ADMIN_API_TOKEN>`. State-changing cookie requests need the `X-CSRF-Token` header.
- Set `ADMIN_LISTEN` to expose `/metrics` and optional `/debug/pprof/` on a private listener. Protect that listener with `ADMIN_API_TOKEN` when it is not isolated.
- Docker images run as non-root UID/GID `65532`. The host bind folders `./logs` and `./sessions` must be writable by that user, for example `chown -R 65532:65532 logs sessions`. `fsb.env` is mounted read-only.
- The container health check uses `fsb healthcheck`. It calls `/healthz` on `127.0.0.1:$PORT`.
- `GET /healthz` is a liveness check. `GET /readyz` checks the database and at least one healthy worker.

## Credits

- [@celestix](https://github.com/celestix) for [gotgproto](https://github.com/celestix/gotgproto)
- [@divyam234](https://github.com/divyam234/teldrive) for his [Teldrive](https://github.com/divyam234/teldrive) Project
- [@krau](https://github.com/krau) for adding image support

## Copyright

Copyright (C) 2026 [EverythingSuckz](https://github.com/EverythingSuckz) under [GNU Affero General Public License](https://www.gnu.org/licenses/agpl-3.0.en.html).

TG-FileStreamBot is Free Software: You can use, study share and improve it at your
will. Specifically you can redistribute and/or modify it under the terms of the
[GNU Affero General Public License](https://www.gnu.org/licenses/agpl-3.0.en.html) as
published by the Free Software Foundation, either version 3 of the License, or
(at your option) any later version. Also keep in mind that all the forks of this repository MUST BE OPEN-SOURCE and MUST BE UNDER THE SAME LICENSE.
