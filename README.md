# Coins

A fast, lightweight, self-hosted personal finance tracker written in Go.

- **Zero JavaScript:** All forms, filters, tag pills, dark mode, donut charts (`conic-gradient`), and dual-bar cashflow charts work purely with HTML5, CSS3, and server-side rendering.
- **Single-binary deployment:** HTML templates and CSS are embedded directly into the Go binary via `//go:embed`.
- **Zero-CGO SQLite:** Uses pure-Go `modernc.org/sqlite` stored in a single local file (`coins.db`) with automatic migrations and first-run sample data.
- **Offline & mobile friendly:** No external CDNs, responsive mobile-first layout, and automatic light/dark mode (`prefers-color-scheme`).

## Features

- **Overview (`/`):** Week, Month, and Year period views with `< Previous` / `Next >` stepping, summary cards (Income, Expenses, Net Balance), pure-CSS conic-gradient expense donut chart, paired Income vs. Expenses bar chart (7 days / 4 weeks / 12 months), and color-coded monthly budget progress bars.
- **Quick Entry (`/add`):** Dedicated fast transaction entry page with Expense/Income toggle, grouped category picker, date, note, and clickable CSS tag pills.
- **Transactions (`/transactions`):** Chronological list grouped by date with Month, Category, and Tag filters, plus full editing (`/transactions/{id}/edit`) and deletion.
- **Recurring (`/recurring`):** Weekly, monthly, and yearly scheduled income/expenses with automatic catch-up generation, month-end clamping, optional end date, and Pause/Resume controls.
- **Categories & Budgets (`/categories`):** Create and edit expense/income categories (icon, color, monthly budget) with safe delete protection for categories in use.
- **Tags (`/tags`):** Create tags and remove unused ones.

## Quick Start

### Prerequisites
- Go 1.22 or newer

### Run directly
```bash
go run . -port 8080 -db coins.db
```

### Build a single binary
```bash
go build -o coins .
./coins -port 8080 -db coins.db
```

Then open [http://localhost:8080](http://localhost:8080) in your browser.

### CLI Flags
| Flag | Default | Description |
|------|---------|-------------|
| `-port` | `8080` | HTTP server port (listens on all interfaces for LAN access) |
| `-db` | `coins.db` | Path to the SQLite database file |
| `-allow-register` | `true` | Allow new user registrations on `/register` (set to `false` once accounts are created) |

### Accessing from your phone on the same network
Because Coins listens on `:<port>` across all network interfaces, you can open `http://<your-computer-lan-ip>:8080` from iOS/Android on the same Wi-Fi network (ensure port `8080` is allowed by your firewall).

## Running Tests

```bash
go test -v ./...
```

## Project Structure

```text
.
├── main.go                 # CLI flags, embedded assets, HTTP server entrypoint
├── internal/
│   ├── db/                 # SQLite store, migrations, seed data, CRUD & chart queries
│   └── handlers/           # Go 1.22+ net/http handlers and template view models
└── web/
    ├── static/style.css    # Vanilla responsive CSS (light + automatic dark mode)
    └── templates/          # Server-rendered Go html/template views
```

## License

Licensed under the [PolyForm Noncommercial License 1.0.0](LICENSE) (`PolyForm-Noncommercial-1.0.0`). Personal and noncommercial self-hosting is free; commercial use is not permitted.
