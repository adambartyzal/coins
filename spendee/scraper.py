import json
import time
import requests

# 1. Vlož svůj Bearer token z DevTools -> Network -> Headers -> Authorization
TOKEN = "Bearer VLOZ_SVUJ_TOKEN_ZDE"

# 2. Vlož URL požadavku na transakce z DevTools (bez parametrů limit/offset na konci)
# Obvykle vypadá nějak takto (zkontroluj v Network tabu):
API_URL = "https://api.spendee.com/v2/transactions"

# Pokud API vyžaduje ID peněženky v parametrech, doplň ho sem (jinak nech None)
WALLET_ID = None

headers = {
    "Authorization": TOKEN,
    "Accept": "application/json",
    "User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36",
}

all_transactions = []
limit = 100
offset = 0

print("Stahuji transakce ze Spendee...")

while True:
    params = {
        "limit": limit,
        "offset": offset,
    }
    if WALLET_ID:
        params["wallet_id"] = WALLET_ID

    response = requests.get(API_URL, headers=headers, params=params)

    if response.status_code == 401:
        print("Chyba 401: Token vypršel nebo je neplatný. Zkopíruj čerstvý z prohlížeče.")
        break
    elif response.status_code != 200:
        print(f"Chyba HTTP {response.status_code}: {response.text}")
        break

    data = response.json()

    # Spendee API vrací data buď přímo jako list, nebo pod klíčem 'data' / 'items'
    if isinstance(data, list):
        batch = data
    elif isinstance(data, dict):
        batch = data.get("data") or data.get("items") or data.get("transactions") or []
    else:
        batch = []

    if not batch:
        print("Hotovo, žádné další transakce nenalezeny.")
        break

    all_transactions.extend(batch)
    print(f"Staženo celkem: {len(all_transactions)} transakcí...")

    # Pokud přišlo méně položek než limit, jsme na konci historie
    if len(batch) < limit:
        break

    offset += limit
    time.sleep(0.5)  # Slušná pauza, ať nezatěžujeme server a nedostaneme rate-limit

with open("spendee_export.json", "w", encoding="utf-8") as f:
    json.dump(all_transactions, f, ensure_ascii=False, indent=2)

print(f"Uloženo {len(all_transactions)} transakcí do spendee_export.json")
