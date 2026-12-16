export type InventorySnapshot = {
  id: number
  snapshot_at: string
  provider: string
  engine: string
  region: string
  az?: string | null
  db_identifier: string
  cluster_identifier?: string | null
  instance_identifier?: string | null
  role?: string | null
  engine_version?: string | null
  instance_class?: string | null
  storage_type?: string | null
  cluster_endpoint?: string | null
  cluster_reader_endpoint?: string | null
  instance_endpoint?: string | null
  tags?: Record<string, string>
  mapping_status: 'matched' | 'unmatched' | 'ambiguous' | string
  mapping_connections?: string[]
}

export type DBObjectSnapshot = {
  id: number
  snapshot_at: string
  db_connection_id: number
  connection_name: string
  engine: string
  cluster_name?: string | null
  node_name?: string | null
  database_name: string
  schema_name: string
  table_name: string
  row_count: number
  data_size_bytes: number
  index_size_bytes: number
  // InnoDB TOTAL_ROW_VERSIONS; null when the server predates MySQL 8.0.29 or the engine is not MySQL.
  instant_row_versions?: number | null
  // Space the table could give back when rebuilt: MySQL DATA_FREE; PostgreSQL an estimate of table plus
  // B-tree index bloat. null when not measured. Ratios are 0–1; table/index ratios are PostgreSQL only.
  fragmentation_bytes?: number | null
  index_fragmentation_bytes?: number | null
  fragmentation_ratio?: number | null
  table_fragmentation_ratio?: number | null
  index_fragmentation_ratio?: number | null
}

export type DBPartitionLevel = 'critical' | 'warning' | 'ok' | 'info'

export type DBPartitionAssessment = {
  level: DBPartitionLevel
  kind: 'time' | 'auto_increment' | 'numeric' | 'not_range' | 'unsupported'
  reasons: string[]
  has_maxvalue: boolean
  maxvalue_partition?: string
  maxvalue_rows: number
  last_bound?: string
  last_bound_at?: string
  remaining_days?: number
  current_value?: number
  remaining_values?: number
  interval?: string
  fix_sql?: string
  fix_notes: string[]
}

export type DBPartitionSnapshot = {
  id: number
  snapshot_at: string
  db_connection_id: number
  connection_name: string
  database_name: string
  table_name: string
  partition_method: string
  subpartition_method?: string | null
  partition_expression: string
  partition_count: number
  key_column_type?: string | null
  key_column_auto_increment: boolean
  auto_increment_value?: number | null
  partitions: Array<{ name: string; ordinal: number; description: string; rows: number }>
  assessment: DBPartitionAssessment
}

export type DBObjectConnectionOption = {
  id: number
  name: string
  db_type: string
}
