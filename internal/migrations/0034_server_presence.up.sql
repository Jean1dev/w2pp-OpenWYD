-- 0034_server_presence — players online for the portal (wyd-plataforma #40).
--
-- tmServer keeps its sessions in memory only, so it reports the count through
-- dbServer (ReportPresence) about once a minute and web-api reads this row
-- (ServerStatusService). One row: there is a single tmServer.
-- peak_today is the highest count of peak_day, the calendar day in
-- America/Sao_Paulo; the first report of a new day starts it over.

CREATE TABLE server_presence (
    id         SMALLINT PRIMARY KEY CHECK (id = 1),
    online     INTEGER NOT NULL CHECK (online >= 0),
    peak_today INTEGER NOT NULL CHECK (peak_today >= 0),
    peak_day   DATE NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
