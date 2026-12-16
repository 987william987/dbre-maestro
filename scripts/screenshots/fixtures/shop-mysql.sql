-- Demo target for documentation screenshots: an invented online shop. No real data.
SET NAMES utf8mb4;
USE shop;

CREATE TABLE customers (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT 'primary key',
  email VARCHAR(128) NOT NULL COMMENT 'login email',
  display_name VARCHAR(64) NOT NULL COMMENT 'display name',
  phone VARCHAR(32) NOT NULL DEFAULT '' COMMENT 'contact phone',
  tier VARCHAR(16) NOT NULL DEFAULT 'standard' COMMENT 'membership tier',
  db_created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'row created at',
  db_updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3) COMMENT 'row updated at',
  PRIMARY KEY (id),
  UNIQUE KEY uk_customers_email (email)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='shop customers';

CREATE TABLE products (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT 'primary key',
  sku VARCHAR(32) NOT NULL COMMENT 'stock keeping unit',
  title VARCHAR(128) NOT NULL COMMENT 'product title',
  price_cents INT UNSIGNED NOT NULL COMMENT 'price in cents',
  stock INT NOT NULL DEFAULT 0 COMMENT 'units in stock',
  db_created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'row created at',
  db_updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3) COMMENT 'row updated at',
  PRIMARY KEY (id),
  UNIQUE KEY uk_products_sku (sku)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='product catalog';

CREATE TABLE orders (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT 'primary key',
  customer_id BIGINT UNSIGNED NOT NULL COMMENT 'customers.id',
  status VARCHAR(16) NOT NULL DEFAULT 'pending' COMMENT 'pending / paid / shipped / cancelled',
  total_cents INT UNSIGNED NOT NULL COMMENT 'order total in cents',
  placed_at DATETIME(3) NOT NULL COMMENT 'when the order was placed',
  db_created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'row created at',
  db_updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3) COMMENT 'row updated at',
  PRIMARY KEY (id),
  KEY idx_orders_customer (customer_id),
  KEY idx_orders_placed_at (placed_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='customer orders';

CREATE TABLE order_items (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT 'primary key',
  order_id BIGINT UNSIGNED NOT NULL COMMENT 'orders.id',
  product_id BIGINT UNSIGNED NOT NULL COMMENT 'products.id',
  quantity INT UNSIGNED NOT NULL COMMENT 'units ordered',
  unit_price_cents INT UNSIGNED NOT NULL COMMENT 'price at purchase time',
  db_created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'row created at',
  db_updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3) COMMENT 'row updated at',
  PRIMARY KEY (id),
  KEY idx_order_items_order (order_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='order line items';

SET SESSION cte_max_recursion_depth = 100000;
INSERT INTO customers (email, display_name, phone, tier)
WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM s WHERE n < 2000)
SELECT CONCAT('customer', n, '@example.com'), CONCAT('Customer ', n), CONCAT('+1-555-01', LPAD(n % 100, 2, '0')), ELT(1 + n % 3, 'standard', 'silver', 'gold') FROM s;

INSERT INTO products (sku, title, price_cents, stock)
WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM s WHERE n < 300)
SELECT CONCAT('SKU-', LPAD(n, 5, '0')), CONCAT(ELT(1 + n % 5, 'Desk Lamp', 'Notebook', 'Water Bottle', 'Backpack', 'Headphones'), ' #', n), 500 + (n * 37) % 20000, (n * 13) % 400 FROM s;

INSERT INTO orders (customer_id, status, total_cents, placed_at)
WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM s WHERE n < 20000)
SELECT 1 + n % 2000, ELT(1 + n % 4, 'pending', 'paid', 'shipped', 'cancelled'), 1000 + (n * 53) % 90000, TIMESTAMPADD(MINUTE, -n * 7, NOW(3)) FROM s;

INSERT INTO order_items (order_id, product_id, quantity, unit_price_cents)
WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM s WHERE n < 40000)
SELECT 1 + n % 20000, 1 + n % 300, 1 + n % 4, 500 + (n * 37) % 20000 FROM s;

ANALYZE TABLE customers, products, orders, order_items;
