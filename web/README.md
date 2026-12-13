# phpship dashboard

Next.js dashboard for the phpship Go API. Same-origin: every `/api/*`
request is proxied to Go by `app/api/[...path]/route.ts`, so the session
cookie and CSRF flow work unchanged.

## Develop

```bash
bun install
PHPSHIP_API_URL=http://127.0.0.1:8080 bun dev
```

Run the Go server first (`phpship server`); the dashboard needs it for
every page except `/login` and `/setup`.

## Production

```bash
bun install
bun run build
PHPSHIP_API_URL=http://127.0.0.1:8080 bun run start -- --port 3000
```

The API address is read at request time, so one build works against any
Go server. No mock data: every page loads live API state.
