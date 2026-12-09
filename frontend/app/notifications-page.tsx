import { AlertFeed, NotificationStatus } from "@/components/monitor/bottom-panels"

export default function NotificationsPage() {
  return (
    <section className="space-y-4">
      <header className="flex items-baseline justify-between">
        <div>
          <h1 className="text-lg font-semibold text-foreground">{"通知渠道"}</h1>
          <p className="text-xs text-muted-foreground">
            {"Telegram / Webhook / 邮件 (SMTP) / 企业微信 / 钉钉 / 飞书 / Server酱³。每个渠道可单独订阅指定上游、事件、分组及自有站点运维告警。"}
          </p>
        </div>
      </header>
      <NotificationStatus />
      <AlertFeed />
    </section>
  )
}
