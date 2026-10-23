export const MAESTRO_REALTIME_EVENT = 'maestro:realtime'

export type MaestroRealtimeEvent =
  | {
      event: 'ticket.updated'
      data: {
        ticket_id: number
        status?: string
      } | null
    }
  | {
      event: 'notification.created'
      data: unknown
    }
  | {
      event: 'binlog_export.job.updated'
      data: { job_id: number } | null
    }
  | {
      event: 'table_schema.sync_job.updated'
      data: { job_id: number } | null
    }
  | {
      event: 'change_plan.updated'
      data: { plan_id: number } | null
    }
  | {
      event: 'data_archive.run.updated'
      data: {
        task_id: number
        run_id: number
      } | null
    }
  | {
      event: string
      data: unknown
    }
