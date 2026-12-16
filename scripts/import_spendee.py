#!/usr/bin/env python3
"""Import Spendee GDPR JSON export into a Coins SQLite database.

Usage examples:
  # Preview what will be imported without writing anything:
  python3 scripts/import_spendee.py --file spendee/gdpr-export.json --db coins.db --email you@example.com --dry-run

  # Replace your existing test data with the Spendee import (+ recurring rules):
  python3 scripts/import_spendee.py --file spendee/gdpr-export.json --db coins.db --email you@example.com --replace --import-recurring
"""

import argparse
import datetime
import json
import sqlite3
import sys

CATEGORY_EMOJIS = {
    "extra income": "✨",
    "business": "💼",
    "gifts": "🎁",
    "salary": "💰",
    "loan": "🏦",
    "travel": "✈️",
    "food & drink": "🍔",
    "bills": "🧾",
    "entertainment": "🎮",
    "home": "🏡",
    "utilities": "💡",
    "shopping": "🛍️",
    "accommodation": "🏨",
    "healthcare": "💊",
    "other": "📦",
    "clothing": "👕",
    "transportation": "🚇",
    "groceries": "🛒",
    "drinks": "🍺",
    "hobbies": "🎨",
    "education": "📚",
    "cinema": "🎬",
    "rent": "🏠",
    "savings": "🐷",
    "phone": "📱",
    "sport": "🏃",
    "debt": "💳",
    "sweets": "🍰",
    "car": "🚗",
    "transfer": "🔄",
}

REPEAT_MAP = {
    "every week": "weekly",
    "every month": "monthly",
    "every year": "yearly",
}


def pick_emoji(name: str, cat_type: str) -> str:
    key = name.strip().lower()
    if key in CATEGORY_EMOJIS:
        return CATEGORY_EMOJIS[key]
    if cat_type == "income":
        return "💵"
    if cat_type == "transfer":
        return "🔄"
    return "🏷️"


def add_months_clamped(d: datetime.date, months: int) -> datetime.date:
    y = d.year + (d.month - 1 + months) // 12
    m = (d.month - 1 + months) % 12 + 1
    next_m = m + 1 if m < 12 else 1
    next_y = y if m < 12 else y + 1
    last_day = (datetime.date(next_y, next_m, 1) - datetime.timedelta(days=1)).day
    return datetime.date(y, m, min(d.day, last_day))


def next_future_date(date_str: str, freq: str, today: datetime.date) -> str:
    d = datetime.date.fromisoformat(date_str[:10])
    guard = 0
    while d <= today and guard < 1000:
        if freq == "weekly":
            d += datetime.timedelta(days=7)
        elif freq == "monthly":
            d = add_months_clamped(d, 1)
        elif freq == "yearly":
            d = add_months_clamped(d, 12)
        else:
            break
        guard += 1
    return d.isoformat()


def parse_args() -> argparse.Namespace:
    p = argparse.ArgumentParser(description="Import Spendee GDPR JSON export into Coins SQLite DB")
    p.add_argument("--file", required=True, help="Path to Spendee gdpr-export.json")
    p.add_argument("--db", default="coins.db", help="Path to Coins SQLite database (default: coins.db)")
    p.add_argument("--email", required=True, help="Coins account email to import data into")
    p.add_argument("--replace", action="store_true", help="Clear existing transactions/categories/recurring for this user before importing")
    p.add_argument("--import-recurring", action="store_true", help="Also import active Spendee recurring templates")
    p.add_argument("--dry-run", action="store_true", help="Preview counts without modifying the database")
    return p.parse_args()


def main() -> int:
    args = parse_args()

    with open(args.file, "r", encoding="utf-8") as f:
        data = json.load(f)

    wallets = data.get("wallets") or []
    if not wallets:
        print("Error: No wallets found in export.", file=sys.stderr)
        return 1

    spendee_cats = {c["uuid"]: c for c in data.get("categories", [])}

    # Collect active transactions across all wallets
    regular_txs = []
    transfer_txs = []
    skipped_deleted = 0
    skipped_zero = 0

    for w in wallets:
        for t in w.get("transactions", []):
            if t.get("status") != "active":
                skipped_deleted += 1
                continue
            raw_amt = float(t.get("amount", 0))
            cents = int(round(abs(raw_amt) * 100))
            if cents <= 0:
                skipped_zero += 1
                continue

            date_str = (t.get("start_date") or "")[:10]
            note = (t.get("note") or "").strip()
            ttype = t.get("type")

            orig_cur = (t.get("foreign_currency") or "").strip().upper()
            orig_amt = int(round(abs(float(t.get("foreign_amount") or 0)) * 100)) if orig_cur else 0
            ex_rate = abs(float(t.get("foreign_rate") or 1.0)) if orig_cur else 1.0
            if ex_rate <= 0:
                ex_rate = 1.0

            if ttype == "TRANSFER":
                transfer_txs.append({
                    "amount": cents,
                    "type": "transfer",
                    "direction": "in" if raw_amt > 0 else "out",
                    "date": date_str,
                    "note": note,
                    "original_amount": orig_amt,
                    "original_currency": orig_cur,
                    "exchange_rate": ex_rate,
                })
            elif ttype == "REGULAR":
                tx_type = "income" if raw_amt > 0 else "expense"
                cat_uuid = t.get("category_uuid")
                if cat_uuid not in spendee_cats:
                    continue
                regular_txs.append({
                    "amount": cents,
                    "type": tx_type,
                    "category_uuid": cat_uuid,
                    "date": date_str,
                    "note": note,
                    "original_amount": orig_amt,
                    "original_currency": orig_cur,
                    "exchange_rate": ex_rate,
                })

    # Active categories (plus any category referenced by active transactions)
    used_cat_uuids = {t["category_uuid"] for t in regular_txs}
    cats_to_import = [
        c for c in data.get("categories", [])
        if c.get("status") == "active" or c["uuid"] in used_cat_uuids
    ]

    # Active recurring templates
    recurring_to_import = []
    today = datetime.date.today()
    for w in wallets:
        for tpl in w.get("transaction_templates", []):
            if tpl.get("status") != "active":
                continue
            freq = REPEAT_MAP.get((tpl.get("repeat") or "").strip().lower())
            if not freq:
                continue
            raw_amt = float(tpl.get("amount", 0))
            cents = int(round(abs(raw_amt) * 100))
            if cents <= 0:
                continue
            base_date = (tpl.get("last_instance_date") or tpl.get("start_date") or today.isoformat())[:10]
            next_date = next_future_date(base_date, freq, today)
            if tpl.get("type") == "TRANSFER":
                recurring_to_import.append({
                    "amount": cents,
                    "type": "transfer",
                    "direction": "in" if raw_amt > 0 else "out",
                    "category_uuid": None,
                    "frequency": freq,
                    "next_date": next_date,
                    "note": (tpl.get("note") or "").strip(),
                })
            elif tpl.get("category_uuid") in spendee_cats:
                recurring_to_import.append({
                    "amount": cents,
                    "type": "income" if raw_amt > 0 else "expense",
                    "category_uuid": tpl["category_uuid"],
                    "frequency": freq,
                    "next_date": next_date,
                    "note": (tpl.get("note") or "").strip(),
                })

    print("=== Spendee GDPR Import Summary ===")
    print(f"Categories to import:     {len(cats_to_import)} (+ 1 Transfer category)")
    print(f"Regular transactions:     {len(regular_txs)}")
    print(f"Transfer transactions:    {len(transfer_txs)}")
    print(f"Skipped (deleted / 0):    {skipped_deleted} deleted, {skipped_zero} zero-amount")
    print(f"Recurring rules found:    {len(recurring_to_import)} (import={'yes' if args.import_recurring else 'no'})")

    if args.dry_run:
        print("\n[dry-run] No database changes made.")
        return 0

    conn = sqlite3.connect(args.db, timeout=10.0)
    conn.execute("PRAGMA foreign_keys = ON;")
    cur = conn.cursor()

    email = args.email.strip().lower()
    row = cur.execute("SELECT id FROM users WHERE email = ?", (email,)).fetchone()
    if not row:
        print(f"Error: User {email!r} not found in {args.db}. Register the account in Coins first.", file=sys.stderr)
        return 1
    user_id = row[0]

    # Verify DB schema supports 'transfer'
    cat_ddl = cur.execute("SELECT sql FROM sqlite_master WHERE type='table' AND name='categories'").fetchone()
    if not cat_ddl or "'transfer'" not in cat_ddl[0].lower():
        print("Error: Database schema does not support 'transfer' yet. Start the updated ./coins binary once first so migrations run.", file=sys.stderr)
        return 1

    try:
        cur.execute("BEGIN")

        if args.replace:
            cur.execute("DELETE FROM transactions WHERE user_id = ?", (user_id,))
            cur.execute("DELETE FROM recurring_rules WHERE user_id = ?", (user_id,))
            cur.execute("DELETE FROM categories WHERE user_id = ?", (user_id,))

        # Map existing categories by (lower(name), type) to avoid duplicates
        existing_cats = {
            (name.strip().lower(), ctype): cid
            for cid, name, ctype in cur.execute(
                "SELECT id, name, type FROM categories WHERE user_id = ?", (user_id,)
            )
        }

        uuid_to_cat_id = {}
        created_cats = 0
        for c in cats_to_import:
            name = c["name"].strip()
            ctype = c["type"]
            color = c.get("color") or "#3498db"
            icon = pick_emoji(name, ctype)
            key = (name.lower(), ctype)
            if key in existing_cats:
                uuid_to_cat_id[c["uuid"]] = existing_cats[key]
            else:
                cur.execute(
                    "INSERT INTO categories (user_id, name, type, color, icon, monthly_budget) VALUES (?, ?, ?, ?, ?, 0)",
                    (user_id, name, ctype, color, icon),
                )
                cid = cur.lastrowid
                existing_cats[key] = cid
                uuid_to_cat_id[c["uuid"]] = cid
                created_cats += 1

        # Ensure Transfer Out / Transfer In categories exist (both type='transfer')
        def ensure_transfer_cat(name: str, color: str, icon: str) -> int:
            nonlocal created_cats
            k = (name.lower(), "transfer")
            if k in existing_cats:
                return existing_cats[k]
            cur.execute(
                "INSERT INTO categories (user_id, name, type, color, icon, monthly_budget) VALUES (?, ?, 'transfer', ?, ?, 0)",
                (user_id, name, color, icon),
            )
            cid = cur.lastrowid
            existing_cats[k] = cid
            created_cats += 1
            return cid

        transfer_out_cat_id = ensure_transfer_cat("Transfer Out", "#64748b", "↗️")
        transfer_in_cat_id = ensure_transfer_cat("Transfer In", "#0ea5e9", "↙️")

        # Insert regular transactions
        for t in regular_txs:
            cur.execute(
                """INSERT INTO transactions
                   (user_id, amount, type, category_id, date, note, original_amount, original_currency, exchange_rate)
                   VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)""",
                (
                    user_id, t["amount"], t["type"], uuid_to_cat_id[t["category_uuid"]],
                    t["date"], t["note"], t["original_amount"], t["original_currency"], t["exchange_rate"],
                ),
            )

        # Insert transfer transactions
        for t in transfer_txs:
            cat_id = transfer_in_cat_id if t["direction"] == "in" else transfer_out_cat_id
            cur.execute(
                """INSERT INTO transactions
                   (user_id, amount, type, category_id, date, note, original_amount, original_currency, exchange_rate)
                   VALUES (?, ?, 'transfer', ?, ?, ?, ?, ?, ?)""",
                (
                    user_id, t["amount"], cat_id, t["date"], t["note"],
                    t["original_amount"], t["original_currency"], t["exchange_rate"],
                ),
            )

        imported_recurring = 0
        if args.import_recurring:
            for r in recurring_to_import:
                if r["type"] == "transfer":
                    cat_id = transfer_in_cat_id if r.get("direction") == "in" else transfer_out_cat_id
                else:
                    cat_id = uuid_to_cat_id.get(r["category_uuid"])
                if not cat_id:
                    continue
                cur.execute(
                    "INSERT INTO recurring_rules (user_id, amount, type, category_id, frequency, next_date, end_date, note, active) VALUES (?, ?, ?, ?, ?, ?, '', ?, 1)",
                    (user_id, r["amount"], r["type"], cat_id, r["frequency"], r["next_date"], r["note"]),
                )
                imported_recurring += 1

        conn.commit()
        print(f"\nImported into user {email} (id={user_id}):")
        print(f"  +{created_cats} categories")
        print(f"  +{len(regular_txs)} regular transactions")
        print(f"  +{len(transfer_txs)} transfer transactions")
        if args.import_recurring:
            print(f"  +{imported_recurring} recurring rules")
        return 0
    except Exception as exc:
        conn.rollback()
        print(f"Import failed (rolled back): {exc}", file=sys.stderr)
        return 1
    finally:
        conn.close()


if __name__ == "__main__":
    sys.exit(main())
