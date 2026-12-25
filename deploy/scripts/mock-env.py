"""Generate a fresh offline Compose environment without reading production secrets."""
import base64
import hashlib
import json
import secrets
from pathlib import Path

products = {
    "mock_success": 1,
    "mock_pending": 2,
    "mock_failed": 3,
    "mock_timeout": 4,
    "mock_no_stock": 5,
    "mock_no_balance": 6,
}
token = secrets.token_hex(32)
password = secrets.token_hex(24)
client = {
    "id": "mock-shop",
    "sha256": hashlib.sha256(token.encode()).hexdigest(),
    "scopes": ["catalog:read", "balance:read", "orders:create", "orders:read", "delivery:read"],
    "products": list(products),
    "max_quantity": 1,
    "max_order_usd": "1.00",
}
settings = {
    "DD_API_IMAGE": "digitaldistributor-api:mock",
    "DD_XIANYU_IMAGE": "digitaldistributor-xianyu:mock",
    "DD_API_PORT": "13000",
    "DD_XY_PORT": "13001",
    "DD_POSTGRES_PORT": "15432",
    "SUPPLIER_MODE": "mock",
    "PURCHASE_ENABLED": "true",
    "POSTGRES_PASSWORD": password,
    "CORE_TOKEN": token,
    "CLIENTS_JSON": [client],
    "PRODUCTS_JSON": {name: {"supplier_id": number} for name, number in products.items()},
    "CARD_ACTIVE_KEY": "mock",
    "CARD_KEYS_JSON": {"mock": base64.b64encode(secrets.token_bytes(32)).decode()},
    "XY_DATABASE_URL": f"postgres://distributor:{password}@postgres:5432/distributor?sslmode=disable",
    "XY_TOKEN": secrets.token_hex(32),
    "XY_SHOP": "mock-shop",
    "XY_ACCOUNT": "mock-account",
    "XY_ITEMS_JSON": {name: {"product_id": name, "max_unit_price": "1.00"} for name in products},
}
path = Path(".env.mock")
path.touch(mode=0o600, exist_ok=False)
with path.open("w") as output:
    for key, value in settings.items():
        if isinstance(value, (dict, list)):
            value = json.dumps(value, separators=(",", ":"))
        print(f"{key}='{value}'", file=output)
