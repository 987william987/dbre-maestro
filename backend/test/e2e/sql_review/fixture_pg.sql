-- PostgreSQL target for the SQL review e2e (group P).
CREATE TABLE orders (id bigint PRIMARY KEY, user_id bigint NOT NULL, amount numeric(18,2) NOT NULL DEFAULT 0, status text NOT NULL DEFAULT 'new', created_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE users (id bigint PRIMARY KEY, email text NOT NULL, name text);
INSERT INTO users SELECT g, 'u' || g || '@x.io', 'n' || g FROM generate_series(1, 200) g;
INSERT INTO orders SELECT g, (g % 200) + 1, g, 'new', now() FROM generate_series(1, 2000) g;
