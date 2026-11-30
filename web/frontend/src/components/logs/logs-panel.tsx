/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

import { useEffect, useRef } from "react"
import { useTranslation } from "react-i18next"

import { AnsiLogLine } from "@/components/logs/ansi-log-line"
import { ScrollArea } from "@/components/ui/scroll-area"

type LogsPanelProps = {
  logs: string[]
  /** Shown when there is nothing to list; defaults to the log wording. */
  emptyText?: string
}

export function LogsPanel({ logs, emptyText }: LogsPanelProps) {
  const { t } = useTranslation()
  const scrollRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (scrollRef.current) {
      scrollRef.current.scrollIntoView({ behavior: "smooth" })
    }
  }, [logs])

  return (
    <div
      role="log"
      className="relative flex-1 overflow-hidden rounded-lg border border-zinc-800 bg-zinc-950 text-zinc-100"
    >
      <ScrollArea className="h-full">
        <div className="relative p-4 font-mono text-sm leading-relaxed">
          {logs.length === 0 ? (
            <div className="text-zinc-500 italic">
              {emptyText ?? t("pages.logs.empty")}
            </div>
          ) : (
            logs.map((log, index) => <AnsiLogLine key={index} line={log} />)
          )}
          <div ref={scrollRef} />
        </div>
      </ScrollArea>
    </div>
  )
}
