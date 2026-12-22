-- 真實提交測試的目標庫資料：t_order 2 萬列（超過 high_row_count 預設門檻 1 萬），
-- 含可觸發冗餘索引（idx_ab）、TEXT 前綴索引（body）、NULL→NOT NULL 重建（name）的欄位。
SET SESSION cte_max_recursion_depth = 30000;
CREATE DATABASE e2e_app;
USE e2e_app;
CREATE TABLE t_order (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT 'pk',
  user_id BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'user',
  amount INT NOT NULL DEFAULT 0 COMMENT 'amount',
  name VARCHAR(50) NULL COMMENT 'name',
  a INT NOT NULL DEFAULT 0 COMMENT 'a',
  b INT NOT NULL DEFAULT 0 COMMENT 'b',
  body TEXT NULL COMMENT 'body',
  db_created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'c',
  db_updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3) COMMENT 'u',
  is_deleted TINYINT NOT NULL DEFAULT 0 COMMENT 'd',
  PRIMARY KEY (id), KEY idx_ab (a, b), KEY idx_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='orders';
INSERT INTO t_order (user_id, amount, a, b)
  WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM seq WHERE n < 20000)
  SELECT n % 500, n, n % 7, n % 11 FROM seq;
CREATE TABLE t_small (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY COMMENT 'pk',
  v INT NOT NULL DEFAULT 0 COMMENT 'v'
) COMMENT='small';
INSERT INTO t_small (v) VALUES (1), (2), (3);
-- 分區表：分區維護語句無法探測演算法（ALGORITHM 子句接在 DROP PARTITION 後是語法錯誤），計畫要直接選 Native。
CREATE TABLE t_part (
  id BIGINT UNSIGNED NOT NULL COMMENT 'pk',
  d INT NOT NULL DEFAULT 0 COMMENT 'd',
  PRIMARY KEY (id, d)
) COMMENT='partitioned'
PARTITION BY RANGE (d) (
  PARTITION p1 VALUES LESS THAN (10),
  PARTITION p2 VALUES LESS THAN (20),
  PARTITION p3 VALUES LESS THAN (30)
);
INSERT INTO t_part (id, d) VALUES (1, 5), (2, 15), (3, 25);
ANALYZE TABLE t_order, t_small, t_part;
