import { usePreferences, useReports } from "../api";
import { Card, ErrorNote, Loading, Page, PageHeader, VerdictChip } from "../components/ui";
import { browserZone, dateTime, reportKindLabel } from "../format";
import { useUserId } from "../user";

export function History() {
  const userId = useUserId();
  const prefs = usePreferences(userId);
  const reports = useReports(userId, 30);
  const tz = prefs.data?.timezone ?? browserZone();

  return (
    <>
      <PageHeader title="History" subtitle="Every report we sent you over the last 30 days." />
      <Page>
        {reports.isLoading ? (
          <Card>
            <Loading />
          </Card>
        ) : reports.error ? (
          <Card>
            <ErrorNote error={reports.error} />
          </Card>
        ) : !reports.data?.length ? (
          <Card>
            <p className="text-muted">No reports yet. Save your settings and the first one arrives in a few seconds.</p>
          </Card>
        ) : (
          <div className="grid gap-6 xl:grid-cols-2">
            {reports.data.map((r) => (
              <Card key={r.id}>
                <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <p className="font-serif text-lg font-semibold">{reportKindLabel(r.kind)}</p>
                    <p className="text-sm text-muted">{dateTime(r.generated_at, tz)}</p>
                  </div>
                  <VerdictChip verdict={r.report.weekend?.verdict} />
                </div>
                <pre className="rounded-2xl bg-paper/70 px-4 py-3 font-sans text-sm leading-relaxed whitespace-pre-wrap text-ink/85">
                  {r.report.summary}
                </pre>
              </Card>
            ))}
          </div>
        )}
      </Page>
    </>
  );
}
