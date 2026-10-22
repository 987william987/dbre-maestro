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
