import type { DBConnection } from '@/shared/types/dbConnection'
import type { DropdownOptionGroup } from '@/shared/ui/DropdownSelect'

function formatConnectionGroupLabel(dbType: string) {
  switch (dbType) {
    case 'mysql':
      return 'MySQL'
    case 'postgres':
      return 'PgSQL'
    case 'redis':
      return 'Redis'
    default:
      return dbType.toUpperCase()
  }
}

function getConnectionGroupOrder(dbType: string) {
  switch (dbType) {
    case 'mysql':
      return 1
    case 'postgres':
      return 2
    case 'redis':
      return 3
    default:
      return 99
  }
}

/**
 * Connections as dropdown options grouped by engine (MySQL, PgSQL, Redis, then anything else), each group
 * sorted by name. Every connection picker uses this, so the engine is a heading and not a suffix on each name.
 */
export function groupConnectionOptions<T extends Pick<DBConnection, 'id' | 'name' | 'db_type'>>(connections: ReadonlyArray<T>): DropdownOptionGroup[] {
  const groups = new Map<string, T[]>()
  connections.forEach((connection) => {
    // Some endpoints say "postgresql" and others "postgres": one engine, one heading.
    const engine = connection.db_type === 'postgresql' ? 'postgres' : connection.db_type
    groups.set(engine, [...(groups.get(engine) ?? []), connection])
  })

  return Array.from(groups.entries())
    .sort(([leftType], [rightType]) => {
      const orderDiff = getConnectionGroupOrder(leftType) - getConnectionGroupOrder(rightType)
      return orderDiff || formatConnectionGroupLabel(leftType).localeCompare(formatConnectionGroupLabel(rightType))
    })
    .map(([dbType, groupConnections]) => ({
      label: formatConnectionGroupLabel(dbType),
      options: [...groupConnections]
        .sort((left, right) => left.name.localeCompare(right.name))
        .map((connection) => ({ value: String(connection.id), label: connection.name })),
    }))
}
