CREATE TABLE IF NOT EXISTS dd_wallet (
 account text PRIMARY KEY, balance numeric, revision bigint NOT NULL DEFAULT 0, checked_at timestamptz,
 reconciled_at timestamptz, blocked boolean NOT NULL DEFAULT false
);
CREATE TABLE IF NOT EXISTS dd_orders (
 id text PRIMARY KEY, client_id text NOT NULL, external_id text NOT NULL, product text NOT NULL,
 supplier_product bigint NOT NULL, qty bigint NOT NULL CHECK(qty>0), max_price numeric NOT NULL CHECK(max_price>0),
 account text NOT NULL REFERENCES dd_wallet, intent uuid NOT NULL UNIQUE,
 status text NOT NULL DEFAULT 'PENDING' CHECK(status IN ('PENDING','SUCCESS','FAILED','MANUAL_REVIEW')),
 phase text NOT NULL DEFAULT 'NEW', error_code text, held numeric NOT NULL DEFAULT 0 CHECK(held>=0),
 uid text, txn text, total numeric, key_id text, ciphertext bytea,
 first_sent timestamptz, due timestamptz DEFAULT now(), lease timestamptz, version bigint NOT NULL DEFAULT 0,
 created timestamptz NOT NULL DEFAULT now(), updated timestamptz NOT NULL DEFAULT now(),
 UNIQUE(client_id,external_id), UNIQUE(account,uid),
 CHECK (status <> 'SUCCESS' OR (ciphertext IS NOT NULL AND total IS NOT NULL AND uid IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS dd_queue ON dd_orders(account,due) WHERE status='PENDING';
CREATE INDEX IF NOT EXISTS dd_history ON dd_orders(client_id,created DESC,id DESC);
CREATE TABLE IF NOT EXISTS dd_ledger (
 account text NOT NULL, uid text NOT NULL, kind text NOT NULL, amount numeric NOT NULL,
 before_balance numeric NOT NULL, after_balance numeric NOT NULL, state text NOT NULL, posted text NOT NULL,
 PRIMARY KEY(account,uid)
);
CREATE TABLE IF NOT EXISTS dd_audit (
 event_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, client_id text NOT NULL,
 order_id text NOT NULL, request_id text NOT NULL, action text NOT NULL, at timestamptz DEFAULT now()
);
CREATE INDEX IF NOT EXISTS dd_create_trace ON dd_audit(order_id) WHERE action='CREATE';
