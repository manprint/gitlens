# Bugfix & enhancement — 20/11/2026

QA sessione sul deploy reale. Stato: ✅ fatto · ⏳ aperto.

## Riepilogo

| # | Tema | Stato |
|---|------|-------|
| 1 | "Updated Xs ago" duplicato e barra di stato che si sposta | ✅ |
| 2 | Grafici sincronizzati (tooltip su tutti, rotella che cambia la timeline di tutti) | ✅ |
| 3 | Puntini non spiegati nei grafici Wait events | ✅ |
| 4 | Menu periodo stile AWS Performance Insights + slider di dettaglio | ✅ |
| 5 | Home: "Partial · 1 warning" non cliccabile | ✅ |
| 6 | Deploy server e agent con immagine dev | ✅ |
| 7 | Template notifiche alert: precise (tabella, tupla, sessioni, SQL) e generalizzate | ✅ |
| 8 | Analisi memoria/traffico agent e server | ✅ |
| 9 | Index analysis: sovrapposizioni, flag e suggerimenti chiari, tab Missing indexes, guida | ✅ |
| 10 | Inline Help bilingue EN/IT con link da tutte le sezioni | ✅ |
| 11 | Console in ora di Roma (fuso e lingua dal server, override in Preferences) | ✅ |
| 12 | EXPLAIN / EXPLAIN ANALYZE inutilizzabili (guard troppo rigido, placeholder `$n`) | ✅ |
| 13 | Viewer del piano illeggibile e Plan history incomprensibile | ✅ |
| 14 | Findings: query completa, niente id, colonne snelle, verifica sul DB | ✅ |
| 15 | Testata Instance overview: tab duplicate e UUID invadente | ✅ |

## 1. Freshness duplicata e header che si sposta

**Problema.** In Instance overview "Updated Xs ago" compariva due volte (header della shell + header di pagina). A ogni tick il testo cambiava larghezza, restringeva lo slot `header-status` e faceva saltare la barra dei banner di stato.

**Fix.**
- `Header.tsx`, `AppShell.tsx`: rimosso il `FreshnessBadge` dalla shell; resta quello della pagina (l'header mantiene `ConnectionIndicator` e "Last success").
- `useFreshness.ts`: nuovo campo `ageText` (solo l'età, es. `12s`).
- `FreshnessBadge.tsx`: l'età è in uno slot a larghezza fissa (`inline-block min-w-[3ch] tabular-nums`), quindi da 0s a 99s nulla si sposta.
- Test: `FreshnessBadge.test.tsx` (slot fisso), `shell.test.tsx` WU-05 (nessun badge freshness in `header-controls`).

## 2. Grafici indipendenti, niente zoom con la rotella

**Problema.** Il mouse su un grafico apriva i tooltip su tutti i grafici (`echarts.connect`). La rotella (`dataZoom` `inside`) cambiava la timeline di tutti e riscriveva il range della pagina.

**Fix (tutti i grafici della console).**
- `TimeSeriesChart.tsx`: rimossi la prop `group`, `echarts.connect`, l'handler `datazoom` che scriveva il range nell'URL e `onChartReady`. Ogni grafico ha tooltip e zoom propri.
- `metric.options.ts`, `lag.options.ts`, `ash.options.ts`: rimosso `dataZoom` `type: 'inside'`. Resta solo lo slider in basso, locale al singolo grafico.
- Rimosse le costanti di gruppo `HOST_CHART_GROUP`, `OVERVIEW_CHART_GROUP`, `INDEX_CHART_GROUP` e `ASH_CHART_GROUP`, con le relative prop.
- Test: UI-CLUS-017, UI-ASH-016, ASHGRID-002, ASHOPT-012; e2e VIS-016 riscritto (lo slider zooma solo il proprio grafico e l'URL non cambia).

## 3. Grafici puliti (Wait events)

**Problema.** Nei grafici ASH comparivano puntini non spiegati dalla legenda (marker sui campioni isolati).

**Fix.** `ash.options.ts`: rimossi `isolatedPoints()` e `ISOLATED_SYMBOL_SIZE`; le serie hanno `showSymbol: false`. Snapshot ASHOPT-011 aggiornato (sono cambiate solo le voci `inside`).

**Deciso (21/11): tolte.** Via la linea "CPU count (N)" del grafico ASH e le linee tratteggiate di counter reset in `metric.options.ts`. Un buco nei dati resta un buco nella linea; il numero di interruzioni compare nella riga sotto il titolo del grafico (una interruzione lunga conta una volta). Snapshot ASHOPT-011 e caption aggiornati.

## 4. Range temporale stile AWS Performance Insights

**Fix.**
- `timerange.ts`: preset 15m, 1h, 2h, 4h, 6h, 8h, 24h, 3d, 7d, 14d, 30d (30d = retention di default e `MAX_RANGE_MS`).
- `preferences.ts`: menu di default 1h, 2h, 4h, 6h, 8h, 24h, 3d, 7d (configurabile in Settings).
- Lo slider sotto ogni grafico dà il dettaglio dentro il range scelto.
- Test: TimeRangePicker (ordine dei preset, zoom-out), PREF-008.

## 5. Home: warning di readiness cliccabile

**Problema.** La card cluster mostrava "Partial · 1 warning" con una sola "i" informativa; non si capiva cosa fosse né dove intervenire.

**Fix.**
- `readiness.ts`: `readinessFixPath(id)` produce `/instances/<id>?section=readiness`; `clusterReadiness` restituisce anche `fixInstanceId`, cioè l'istanza con più warning.
- `ClusterCard.tsx`: se lo stato è partial, il badge è un link "Fix ›" alla tab Readiness di quell'istanza, che spiega cosa manca e come correggerlo; il tooltip nomina l'istanza.
- `captions.ts`: `howToRead` aggiornato.
- Test: RDY-UI-012 / RDY-UI-013, RDYLIB-004.

## 6. Deploy

Immagini dev costruite in locale (`Dockerfile.server`, `Dockerfile.agent`, `VERSION=v0.1.0-alpha.7-dev20261120`), copiate con `docker save | ssh docker load`.

| VM | Dir | Prima | Ora | Esito |
|----|-----|-------|-----|-------|
| server `172.31.20.35` | `/home/ubuntu/pglens` | `ghcr.io/manprint/pglens-server:v0.1.0-alpha.7` | `ghcr.io/manprint/pglens-server:dev-20261120` | healthy, `/healthz` e `/readyz` ok, nessun errore nei log |
| agent `172.31.35.203` | `/home/ubuntu/pglens-client` | `ghcr.io/manprint/pglens-agent:v0.1.0-alpha.7` | `ghcr.io/manprint/pglens-agent:dev-20261120` | healthy, nessun errore nei log |

- Nessuna migrazione DB tra alpha.7 e questa build, quindi nessun backup DB richiesto.
- L'agent non ha modifiche di codice: è stato solo riallineato.
- **Rollback**, su ciascuna VM: `cp compose.yml.bak-alpha7-20261120 compose.yml && docker compose up -d`.

## 7. Index analysis

**Problemi.**
- La barra "Search anything" si sovrapponeva al titolo.
- I flag e i valori non erano spiegati.
- La tab dei suggerimenti mostrava numeri senza dire cosa fare.
- Mancava una vista degli indici da creare.
- Alcune colonne delle tabelle si sovrapponevano.

**Fix.**
- **Layout.** Header della pagina e colonne delle tabelle (`IndexesPanel`, `CleanupPanel`, `DeadRowsPanel`, `IndexTaxPanel`, `IndexDetail`) non si sovrappongono più a 1440 e 1920 px.
- **Flag.** `src/lib/indexGuide.ts` descrive ogni flag (`invalid`, `unused`, `duplicate`, …): cosa significa, come leggerlo, cosa fare. Il testo appare nei tooltip dei badge, nei dettagli di riga e nella guida.
- **Nuova tab Missing indexes** (`MissingIndexesPanel.tsx`, logica in `src/lib/missingIndexes.ts`).
  - Raccoglie in un'unica lista:
    - i suggerimenti sugli statement;
    - le foreign key senza indice;
    - le colonne spaziali senza indice GiST;
    - le tabelle lette con full scan.
  - Ogni riga riporta:
    - la raccomandazione: `create`, `test`, `check` o `skip`;
    - l'evidenza (chiamate, tempo, righe lette, peso);
    - il comando `CREATE INDEX CONCURRENTLY …` da copiare.
  - pglens non esegue nulla.
  - Sostituisce la vecchia `SuggestionsPanel`.
- **Guida utente.** È il capitolo "Index analysis" dell'Inline Help (sezione 8): per ogni tab spiega valori, interpretazione e rimedio.
- **Test.** `MissingIndexesPanel.test.tsx`, `missingIndexes.test.ts`, `IndexAnalysisPage*.test.tsx` aggiornati.

## 8. Inline Help

**Richiesta.** Documentazione completa di tutte le funzionalità dentro la console, in EN e IT:
- divisa in sezioni e sottosezioni;
- con link dalle sezioni operative;
- traduzione 1:1, con l'italiano che cita le etichette inglesi della UI.

**Implementazione.**
- **Voce di sidebar** "User guide" sotto "Inline Help" (dopo Alerting).
- **Route** `/help` e `/help/:topicId` (`features/help/HelpPage.tsx`):
  - indice dei capitoli per gruppo;
  - "On this page";
  - ricerca su tutto il testo (anche in IT tramite l'etichetta inglese);
  - selettore English/Italiano, ricordato in `localStorage`;
  - blocchi SQL copiabili.
- **15 capitoli** in `src/lib/help/topics/*.ts`: Getting started, Fleet, Cluster, Slowest queries, Index analysis, Advisor findings, Instance overview, Query performance, Wait events, Locks and activity, Alerts, Events, Alert rules, Silences, Settings.
  - Ogni capitolo spiega ogni tab, card, colonna, filtro, azione e troubleshooting.
  - Il pulsante "Open …" apre la pagina della console. Per le pagine di un server usa l'ultimo server aperto, altrimenti porta a Fleet.
- **Link dalla console** (`components/layout/HelpLink.tsx`, apre in nuova scheda):
  - un link "Help" nell'header di ogni pagina (slot `help` di `PageHeader`);
  - 61 link di sezione, verso pannelli, tabelle e dialog.
- **Test.**
  - `help.test.ts` (HELP-001…010, più 005b), che verifica:
    - testo EN e IT presente ovunque, senza placeholder;
    - stessi `code` e link nelle due lingue;
    - ancore uniche;
    - ogni link interno e ogni `<HelpLink anchor>` della console punta a una sezione esistente.
  - `HelpPage.test.tsx` (HELP-UI-001…006).
  - Le route `/help` sono `exempt` nel controllo Full HD (documentazione lunga, scrolla).
- **Peso.** L'help è un chunk lazy: le pagine importano solo `@/lib/help/href` o `catalog`, quindi l'entry bundle non cresce.
- **Correzione collegata.** Sottotitolo di Events: elenca i tipi di evento che la timeline registra davvero.

**Discrepanze notate durante la scrittura** (corrette, vedi sezione 12):
- Cluster › Events: la caption dice "newest 100 events", ma il codice mostra solo `failover_detected`.
- Wait events: il callout parla di "samples", mentre il server conta tick.
- Il filtro `db` non viene mantenuto passando tra tab e sidebar.

## 9. Deploy Index analysis + Inline Help

Solo il server: nessuna modifica Go, l'agent resta su `dev-20261120`.

| VM | Prima | Ora | Esito |
|----|-------|-----|-------|
| server `172.31.20.35` | `ghcr.io/manprint/pglens-server:dev-20261120` | `ghcr.io/manprint/pglens-server:dev-20261120b` | healthy; `/healthz`, `/readyz`, `/help`, `/help/indexes` → 200; 0 errori nei log; Missing indexes mostra 149 righe sui dati reali |

- **Rollback:** `cd /home/ubuntu/pglens && cp compose.yml.bak-dev20261120-1435 compose.yml && docker compose up -d pglens-server`.

## 10. Template notifiche alert (punto 7)

Prima: una riga, es. `WARNING Deadlocks are occurring cluster=… instance=<uuid> database=syncfleet value=0.0333 at=…`.

Ora ogni notifica (Slack, Google Chat, webhook) porta un dettaglio strutturato, costruito dal server al momento dell'invio:

- **Titolo:** gravità, problema, server / database (es. `🟠 ATTENZIONE · Deadlock · pg1 / app`).
- **Campi** (i vuoti sono omessi):
  - Problema a parole, con la soglia reale della regola;
  - Cluster e Server per nome (indirizzo, ruolo, versione PostgreSQL);
  - Database;
  - Valore misurato con unità e soglia (`2 al minuto (soglia > 0)`, `8,3% (soglia < 15%, per 5 min)`);
  - Dal (data/ora UTC e durata);
  - Dettagli (label);
  - Pagina della console (solo il percorso, es. `Locks and activity › pg1`).
- **Evidenze**, scelte per metrica o tipo di evento, così valgono anche per regole custom sulla stessa metrica:
  - lock, deadlock, query e transazioni lunghe, idle in transaction: la cattura dell'agent con tabella, tupla `ctid`, modo del lock, attesa più lunga, e per ogni sessione pid, utente, applicazione, client, stato, durate, cosa attende, chi la blocca, righe e tabelle tenute, età di xmin, statement;
  - wraparound: le tabelle più vecchie con età e ultimo vacuum;
  - disco: le tabelle più grandi;
  - replica: lag per standby e slot;
  - connessioni: uso e top per applicazione, utente, database, client;
  - check falliti o saltati, ultimo contatto dell'agent, archiver, ultimo evento.
- **Cosa fare:** passi concreti e SQL di sola lettura o da valutare, mai eseguito da pglens. Esempi: `SELECT ctid, * FROM public.orders WHERE ctid = '(3,7)';`, `VACUUM (FREEZE, VERBOSE) …;`, `pg_cancel_backend`/`pg_terminate_backend` solo per il bloccante principale.
- **Lingua:** `PGLENS_LANG` (`en` default, `it`), da cataloghi `internal/i18n/locales/*.json`, pronti per altre lingue.
- **Robustezza:**
  - il dettaglio ha 2 s di tempo massimo;
  - un errore o un panic invia comunque il riepilogo semplice;
  - il retry ricostruisce il dettaglio mancante.
- **Limiti di dimensione:**
  - massimo 6 sessioni e 5 righe di evidenza;
  - statement tagliati a 240 caratteri;
  - testi tagliati ai limiti di Slack e Google Chat.

L'agent ha un nuovo watcher di sola lettura (`internal/watch`), collegato al campionatore ASH:

- legge `pg_locks` solo quando un campione mostra un'attesa su lock;
- cattura lock wait, deadlock, query lunghe, idle in transaction e transazioni lunghe (nuovo tipo, oltre 10 min);
- invia le catture come eventi `*_captured`, visibili in Events con titolo e guida (Help › Events, EN/IT).

**Deploy `dev-20261120c`** (server e agent, nuove modifiche Go):

| VM | Prima | Ora | Esito |
|----|-------|-----|-------|
| server `172.31.20.35` | `pglens-server:dev-20261120b` | `pglens-server:dev-20261120c`, `PGLENS_LANG=it` in `config/server.env` | healthy; `/healthz`, `/readyz`, `/help/events` → 200; log `notifications in "it"` |
| agent `172.31.35.203` | `pglens-agent:dev-20261120` | `pglens-agent:dev-20261120c` | healthy |

- **Rollback server:** `cd /home/ubuntu/pglens && cp compose.yml.bak-dev20261120c-1606 compose.yml && cp config/server.env.bak-dev20261120c-1606 config/server.env && docker compose up -d pglens-server`.
- **Rollback agent:** `cd /home/ubuntu/pglens-client && cp compose.yml.bak-dev20261120c-1607 compose.yml && docker compose up -d`.

## 11. Memoria e traffico dell'agent (punto 8)

**Diagnosi** (misurata sul database `syncfleet`, in sola lettura).
- `index_stats` e `table_stats` leggevano ogni 5 minuti tutte le relazioni: 211k indici e 123k tabelle, circa 95 MB per ciclo. Il selettore poi ne teneva solo il top-N.
- `stat_statements` leggeva ogni minuto 1782 statement con il testo completo: 3,4 MB al minuto, circa 4,9 GB al giorno, anche se il testo serve solo quando il server non lo ha.
- I picchi di RAM (fino a 214 MiB) venivano dal parsing di quelle righe.

**Fix (agent).**
- `cardinality.Selector.Retained` e `scopedSelectors.prefilterLimit`/`retained`: la query SQL legge per ogni ranking solo le prime `max(300, 2·top_n)` righe, nello stesso ordine del selettore (punteggio decrescente, poi chiave in ordine `COLLATE "C"`), più le chiavi ancora trattenute dall'isteresi.
  - La selezione resta identica: lo prova un test di equivalenza su 5000 chiavi e 40 cicli, più INT-PREFILTER-001 (una relazione trattenuta viene letta oltre il limite) su pg15 e pg18.
  - `Partial` confronta ancora con il totale del database (`count(*)` nella stessa query).
- `table_stats` legge la base dai cataloghi (`pg_class`, `pg_stat_get_dead_tuples`) invece che da `pg_stat_user_tables`, il cui `GROUP BY` costava 2,4 volte tanto.
- `stat_statements` lavora in due fasi.
  - Fase 1: metriche più `hashtextextended(query, 0)` al posto del testo.
  - Fase 2: legge il testo solo per gli statement selezionati che il server non ha, il cui hash è cambiato o il cui invio è scaduto (1 h).
  - La cache tiene l'hash, non il testo.

**Misure sul target.**

| Query | Prima | Dopo |
|-------|-------|------|
| `index_stats` | 211k righe, ~60 MB, 1,9 s | 1000 righe, 121 kB, 1,1 s |
| `table_stats` | 123k righe, ~35 MB, 1,1 s | 2857 righe, 306 kB, 0,6 s |
| `stat_statements` (ogni minuto) | 1782 righe, 3,4 MB | 1785 righe, 135 kB, 143 ms (più i soli testi mancanti) |

**Agent `172.31.35.203`** (`docker stats`):

| | `dev-20261120c` | `dev-20261120d` |
|---|---|---|
| Rete in ingresso | 535 MB in 25,5 min, cioè 21,0 MB/min (~30 GB/giorno) | 50,9 MB in 16,2 min, cioè 3,1 MB/min (~4,5 GB/giorno), **−85%** |
| RAM | 39–214 MiB | 13–45 MiB |

- I 106 GB del report iniziale erano coerenti con questo ritmo, accumulato sull'uptime precedente.
- **Rollback agent:** `cd /home/ubuntu/pglens-client && cp compose.yml.bak-dev20261120d-1632 compose.yml && docker compose up -d`.
- **Non fatto (scelta).** Le query di dimensione per singolo oggetto non sono raggruppate, perché ognuna ha il proprio `lock_timeout`.

## 12. Discrepanze dell'Inline Help (sezione 8)

- **Cluster › Events.** La caption `cluster.events-table` ora dice che la tabella mostra solo eventi `failover_detected`, gli ultimi 100, e rimanda alla pagina Events per gli altri tipi.
- **Wait events: tick e campioni.**
  - Il server avvisa quando l'intervallo ha meno di 60 *tick* di campionamento, uno al secondo. Il messaggio diceva "samples", e la UI aggiungeva la somma dei campioni dei backend, ad esempio "fewer than 60 samples… 523 samples were collected".
  - Ora il messaggio è "fewer than 60 sampling ticks in range (the agent samples once per second)", la UI dice "N backend samples".
  - Help EN/IT, README e CONTRIBUTING sono allineati.
  - Rimosso `isUnderSampled`, codice morto con la semantica sbagliata.
- **Filtro `db`.** Le voci della sidebar per il server corrente e le tab di `InstanceHeader` portano `db` alle altre viste: Overview, Query performance, Wait events, Locks. Cambiando server, `db` viene invece eliminato. L'help (query-performance, wait-events, EN/IT) è aggiornato.
- **Test.** UI-SHELL-024, UI-INST-DB-001, UI-ASH-032 aggiornato, TestIntASH011/020.
- **Deploy.** Server `172.31.20.35`: `pglens-server:dev-20261120c` → `dev-20261120d`. Healthy, `/healthz` e `/readyz` 200. Gate web: 1916 test, coverage gate e bundle budget passati.
- **Rollback server:** `cd /home/ubuntu/pglens && cp compose.yml.bak-dev20261120d-1657 compose.yml && docker compose up -d pglens-server`.

## 13. Deadlock: tabella e query nella notifica, analisi in console, fuso orario

Caso reale (16:02 UTC, 17:02 Europe/Rome): la notifica `db.deadlock_rate` non nominava né la tabella né la query.

**Cause**
- Il ciclo vive solo per `deadlock_timeout` (1 s), quindi la sonda lock a 1 Hz spesso non lo vede.
- Nel caso reale i deadlock nascono da `INSERT` su chiave duplicata: chi attende ha solo un lock `transactionid`, nessun lock di tupla, quindi non c'era una relazione da nominare.

**Fix nell'agent (watcher, sola lettura)**
- **Memoria delle attese.** Il watcher ricorda per 2 minuti, per database, le sessioni viste nelle sonde lock (`DeadlockLookback`).
- **Lettura dei contatori.** Finché ne ricorda qualcuna, legge `pg_stat_database.deadlocks`.
- **Deadlock ricostruito.** Se un contatore cresce e nessun ciclo era stato catturato, registra un `deadlock_captured` ricostruito (`rebuilt`, `deadlocks`, `since`) con le sessioni viste.
- **Tabelle scritte.** La sonda lock riporta i lock di relazione `RowExclusiveLock` o più forti (gli indici sono mappati alla loro tabella). La tabella dell'incidente ripiega su quella scritta dalla sessione in attesa e nominata nella sua query.

**Notifica (server)**
- Nuovi campi **Tabella** (con ctid se c'è) e **Query** (fino a 2 statement, 160 caratteri, con pid), sia all'apertura sia alla risoluzione.
- Per un deadlock ricostruito, una riga spiega come è stato ricostruito.
- "Nella console" punta a `Locks and activity › <istanza> › Captured incidents`.

**Console**
- Nuova vista **Captured incidents** in Locks and activity: le catture degli ultimi 7 giorni (al massimo 100).
- Per ciascuna: tabella e riga, lock mode, attesa più lunga, chi ha atteso chi, e ogni sessione con utente, applicazione, client, stato, tempi, righe e tabelle tenute e statement completo copiabile.
- Help EN/IT nella sezione `locks#captured-incidents`.
- API `/api/v1/events`: nuovo filtro `instance_id`, e `type` accetta più tipi separati da virgola.

**Fuso orario**
- Gli orari delle notifiche seguono `PGLENS_TZ` del server (nome IANA; vuoto o sconosciuto = UTC con warning nel log) e mostrano l'abbreviazione del fuso (CET/CEST).
- Il server include `time/tzdata`.
- Il deploy usa `PGLENS_TZ=Europe/Rome`.
- La console mostra ancora gli orari in UTC, con l'etichetta UTC.

**Test (agnostici dal DB)**
- Unit watcher: rebuild da contatore, ciclo già catturato, reset, errori, cap per database, tabella scritta.
- INT-WATCH-004 su pgtest pulito (pg15/pg18): deadlock reale tra due `INSERT`, ricostruito con `public.watch_k`.
- Describer: campi in fire e resolve, riga ricostruita, Europe/Rome.
- API: filtri `instance_id` e tipi multipli.
- Web: INC-UI-001…012.
- Agent: INT-WATCH-010 copre anche indice → tabella nel resolver.

**Deploy `dev-20261120e`** (17:32 UTC, 18:32 Europe/Rome)

| VM | prima | dopo | esito |
|---|---|---|---|
| server `172.31.20.35` | `pglens-server:dev-20261120d` | `pglens-server:dev-20261120e`, `PGLENS_TZ=Europe/Rome` in `config/server.env` | healthy; `/healthz`, `/readyz` 200; log `notifications in "it", times in Europe/Rome` |
| agent `172.31.35.203` | `pglens-agent:dev-20261120d` | `pglens-agent:dev-20261120e` | healthy; DB cliente solo in lettura |

- **Rollback server:** `cd /home/ubuntu/pglens && cp compose.yml.bak-dev20261120e-1732 compose.yml && cp config/server.env.bak-dev20261120e-1732 config/server.env && docker compose up -d pglens-server`.
- **Rollback agent:** `cd /home/ubuntu/pglens-client && cp compose.yml.bak-dev20261120e-1732 compose.yml && docker compose up -d`.
- **Non verificato a video.** La vista Captured incidents sul server reale non è stata controllata con uno screenshot. Nella finestra di 7 giorni ci sono 2 catture `lock_wait`.

## 14. Console in ora di Roma, EXPLAIN, piani, Findings, testata istanza

### 14.1 Fuso orario della console
- `/api/v1/session` espone `PGLENS_TZ` e `PGLENS_LANG`; la console mostra gli orari in quel fuso (deploy: Europe/Rome).
- Override per utente in Settings › Preferences › Time zone.
- URL, export e API restano in UTC.

### 14.2 EXPLAIN utilizzabile
- Il guard non rifiuta più tutto il DB se esiste una funzione utente (es. `public.isnumeric()`): analizza solo le funzioni che lo statement chiama davvero.
- EXPLAIN ANALYZE su statement normalizzati (`$1`, `$2`…): la UI chiede i valori dei parametri e li passa legati (bind), mai concatenati nel testo.
- Statement troncato da `track_activity_query_size`: la UI lo segnala e blocca la richiesta.

### 14.3 Viewer del piano e Plan history
- Albero del piano in stile pev:
  - ogni nodo mostra operazione, relazione, condizioni, righe stimate e reali, loop, tempo nel nodo, buffers;
  - errori di stima marcati (es. `×180 under`).
- Insight in testa (stime sbagliate, spill su disco, seq scan ripetuti) con "Show in plan"; viste Tree/Text/JSON.
- Plan history ridisegnata:
  - tabella delle catture: quando, tipo (EXPLAIN/ANALYZE), shape (fingerprint), costo, tempo, righe, operazione principale; "New shape" quando il piano cambia;
  - una cattura selezionata ne mostra il piano; due selezionate le confrontano operazione per operazione (Changed/Added/Removed, con delta ±%).
- Help EN/IT riscritto (Execution plan, Plan history).

### 14.4 Findings
- La tabella ha 4 colonne: Severity (con lo stato se diverso da open), Finding (titolo intero più la frase della regola), Object, Last seen.
  - Object mostra il testo dello statement o il nome dell'oggetto, mai `queryid:<n>` né UUID.
- Il server unisce il testo della query (`query_text` da `query_texts`) ai finding `queryid:<n>`.
- La card del finding contiene:
  - Statement: testo completo con evidenziazione SQL, copia, queryid esatto, link "Open query details";
  - Where: database, istanza, cluster, first/last seen;
  - What to do: la remediation;
  - **How to verify it on the database**: passi e script SQL per regola (72 regole), sempre `BEGIN TRANSACTION READ ONLY … ROLLBACK`, solo cataloghi e viste di statistica;
  - Evidence formattata: unità, percentuali, date nel fuso della console; la chiave grezza è nel tooltip.
- Script di verifica eseguiti su PostgreSQL 18.6 e 15.19 locali puliti (fixture sintetica): 69/72 ok su entrambi. I 3 restanti sono PostGIS (estensione assente nel test), verificati a vista.
  - Corretti per la portabilità: piano generico via `PREPARE` + `plan_cache_mode = force_generic_plan` (`EXPLAIN (GENERIC_PLAN)` esiste solo da PG16);
  - checkpoint via `query_to_xml` (`pg_stat_checkpointer` PG17+ / `pg_stat_bgwriter`);
  - replay pause solo in recovery.

### 14.5 Testata Instance overview
- Tolto il nav "Instance views" (Overview / Query performance / Wait events / Locks): duplicava il gruppo Instance della sidebar, che porta già il database scelto.
- UUID dell'istanza fuori dalla testata: resta un pulsante discreto "ID" che lo copia, con l'id nel tooltip.
- Tolto anche dal sottotitolo della pagina Wait events.

### 14.6 Timestamp troncati dopo il cambio di fuso
- Con `UTC+1` al posto di `UTC` le colonne orarie troncavano il valore (`21:32:5…`). Il controllo è stato fatto sul server reale, con uno scan di tutte le pagine a 1920. Colpite: Findings, Events, Command audit, Relations observed.
- Nuova larghezza unica `TIMESTAMP_COLUMN_WIDTH` (14.5rem, in `lib/format/timestamp.ts`), che regge anche `UTC+10`. È applicata alle colonne di Findings, Events, Alerts, Silences, Relations, Catalog "State since" e Logical replication. Command audit: la colonna Time perde l'etichetta "Recorded:" (ridondante e causa del taglio) e usa la stessa larghezza.
- Testata istanza: "Last seen" mostra solo l'ora quando è oggi (`formatRecentTimestamp`), con il timestamp completo nel tooltip. La striscia dei fatti non taglia più "Owning cluster".

## 15. Lingua della console: fondamenta (piano 006, F0)

- Decisioni confermate: `PGLENS_LANG=it` sul deploy; selettore solo in Settings › Preferences; glossario D8 (vacuum, WAL, checkpoint, deadlock, ctid, xmin, `pg_*`, setting, SQL restano in inglese).
- `web/src/i18n/`: registro `locales.json` (en, it), formatter ICU con casi condivisi col Go (`testdata/format-cases.json`, eseguiti anche da `internal/i18n/shared_test.go`), store senza Provider, hook `useT`/`useFormat`, pseudo-lingua `en-XA` solo in sviluppo e test, `<html lang>`.
- Lingua: preferenza dell'utente, poi `PGLENS_LANG` dalla sessione, poi il browser, poi inglese. Il catalogo italiano è un chunk lazy (`i18n-it`, 1 KiB; limite 64 KiB nel budget).
- Settings › Preferences: nuovo campo Language; il pannello è il primo tradotto (en/it). Help del capitolo Preferences aggiornato (EN/IT).
- Le altre aree passano all'italiano nelle fasi F2–F4 (stato in `docs/plans/006_plan-I18n/STATE.md`).

## 16. Lingua della console: la shell in italiano (piano 006, F2)

- Tradotti barra laterale, testata (connessione, tema, scorciatoie, Esci), percorso (breadcrumb), selettore dell'intervallo di tempo, controlli comuni delle tabelle (ricerca, filtri, ordinamento, paginazione, righe per pagina, colonne), pulsante Copia, link Guida, ⓘ delle didascalie (Fonte, Unità, Finestra, Come leggerlo, Soglie), stati comuni (errore, Riprova, degradato, dati non aggiornati, troncato, non misurato) e messaggi di errore delle richieste.
- Glossario unico in `docs/i18n/glossary.md`: una sola traduzione per termine; vacuum, WAL, deadlock, lock, wait events, SQL e simili restano in inglese.
- Guardia automatica I18N-021: con la pseudo-lingua nessun testo della shell resta fuori catalogo.
- Le pagine (Flotta, Query, Findings, Alert, …) restano in inglese fino a F3; la shell intorno è già in italiano.
- Corretto anche: in Preferences l'etichetta italiana "Automatico (per pagina)" non è più tagliata.

## 17. Lingua della console: pagine, testi del server, guida e notifiche (piano 006, F3–F8)

- Tutte le pagine in italiano (F3), formati di numeri e date nella lingua scelta (F4: per esempio 12.345,50; decimali dei grafici e dei piani con `formatDecimal`).
- Testi del server nella lingua della console (F5): findings dell'advisor e readiness arrivano tradotti secondo l'header `X-Pglens-Lang`; nel database restano in inglese. I decimali nei messaggi usano la virgola in italiano (`i18n.Fixed`).
- Guida (F6): un capitolo per lingua, caricato solo quando serve; le etichette della console citate nella guida (`{{ui:…}}`) seguono la lingua, quindi guida e pagine usano gli stessi nomi.
- Notifiche (F7): ogni canale (Slack, webhook, Google Chat) ha la sua lingua in Settings › Notifications, oppure il predefinito del server (`PGLENS_LANG`). Vale dal prossimo alert, senza riavvio; il messaggio di prova resta in inglese.
- Grafico ASH, testi vuoti degli indici ed errori di rinomina ora tradotti.
- Gate e documentazione (F8): test e2e live in italiano (I18N-E2E-001: navigazione, testi del server, reload, la pagina italiana entra in Full HD ovunque entra quella inglese); `make i18n-check`; README con `PGLENS_LANG`, `PGLENS_TZ` e la procedura "Adding a language"; capitolo della guida sulle Preferenze aggiornato e titoli di sezione inglesi residui della guida italiana tradotti.
- Rilascio (F9): server `dev-20261121b` (backup `compose.yml.bak-dev-20261121b-013346`, rollback a 21a; `compose.yml.bak-dev-20261121a-012641` per tornare a 20j). Verificati: salute, log, test e2e in italiano, controllo visivo a 1920. Subito dopo un riavvio le colonne Scan e Hit cache degli indici mostrano «Sconosciuto»/«—» per qualche minuto (warm-up del piano 005), poi tornano.

## 18. Panoramica istanza: contenitori coerenti

**Problema.** Dopo le card di panoramica, i gruppi di grafici (Carico di lavoro, Memoria e I/O, WAL e checkpoint, Query, Tabelle e indici) stavano dentro la card dei riquadri, separati da una riga orizzontale e da titoli senza contenitore: due stili diversi nella stessa pagina. Lo stesso nella scheda Host.

**Fix.**
- `ChartGroup` è ora una card come ogni `Section` (bordo, intestazione, caption con ⓘ); richiede un `captionId`. Caption nuove per i 5 gruppi e per i grafici dell'host (EN e IT).
- Panoramica: card Ambito dei database, card dei riquadri, barra di navigazione dei gruppi come card a sé (resta fissa sotto la testata da `xl`), poi una card per gruppo; stessa spaziatura tra tutte le card. Host: card dei riquadri, poi card "Grafici dell'host".
- Test: OVC-003, OVC-006, CGRP-001, CAPTION-PAGE, scansione axe estesa ai grafici (e2e).

## 19. Review completa (21/11)

Corretti:
- **Assi dei grafici in italiano**: i numeri erano in formato inglese (12,345.5) e i giorni in ordine inglese ("Nov 21"); ora 12.345,5 e "21 nov".
- **Tacche degli assi**: byte a passi binari (256 KiB, 512 KiB, 1 MiB invece di 488,3 KiB), durate a passi d'orologio (15 s, 1 min, 5 min invece di 1,7 min), percentuali intere senza ",0", conteggi interi senza tacche frazionarie (niente "1,2 checkpoint").
- **Testata istanza**: l'etichetta del cluster veniva troncata; ora "Cluster".
- **Badge di connessione** in alto: "Connesso" era ambiguo (database monitorato o server pglens?); ora "Server · Connesso".
- **Caption non più vere** (linee tratteggiate, "puntatore e zoom condivisi") riscritte.
- **Prestazioni della console**: il server inviava ~4 MB di JS/CSS/Markdown non compressi. La build scrive ora una copia `.gz` accanto a ogni file di testo (plugin Vite `pglens-gzip`); il server la invia ai browser che accettano gzip (`Content-Encoding: gzip`, `Vary: Accept-Encoding`), senza comprimere a runtime. Totale 4,0 MB → 1,04 MB; primo caricamento (pages + index + echarts + css) ~2,6 MB → ~0,74 MB.
- **Server, memoria**: la cache della readiness teneva per sempre l'ultimo input di ogni istanza (anche cancellata); ora le voci scadute vengono rimosse.

Verificati senza intervento:
- Mappe in memoria del server (staleness, alert, notifier): potate o limitate dal numero di istanze.
- Badge di copertura troncato: voluto (il conteggio resta visibile, il dettaglio nel tooltip).
- Database monitorato irraggiungibile ogni notte dalle 02:00 UTC: è il backup a freddo del cliente (`backup.sh` ferma e riavvia il container `postgis`). Nessuna azione.

Proposte (non fatte, da decidere):
- **Metriche host durante un'interruzione del DB**: l'agent oggi omette il target irraggiungibile dall'envelope (così parte l'orologio di staleness) e con lui le metriche host. Si potrebbero inviare le sole metriche host senza aggiornare `last_seen`: serve una modifica al protocollo agent/server.
- **`GOMEMLIMIT`** per server e agent: limite morbido che fa lavorare il GC prima di crescere; è una scelta di esercizio (valore per VM), non un default del codice.
- **Suite vitest**: 648 s, di cui 55% per importare moduli in ogni file; `isolate: false` la accorcerebbe di ~5 min ma va verificato che nessun test dipenda da stato di modulo pulito.

Rilascio e memoria (21/11, 02:42 UTC): server e agent `dev-20261121c` (backup `compose.yml.bak-dev-20261121c-024233` sul server, `compose.yml.bak-dev-20261121c-024316` sull'agent; rollback: ripristinare il backup e `docker compose up -d`). Il server invia gli asset compressi (JS principale 866 KB → 252 KB).

| RSS (VmRSS) | prima | dopo |
|---|---|---|
| Server, ~23 min di uptime | 50,6 MB (`dev-20261121b`) | 42,8–44,5 MB (−12/−15%) |
| Server, picco (VmHWM) | 63,8 MB | 60,5 MB |
| Server, `docker stats` | 34,6 MiB | 29,3–31,0 MiB |
| Agent, 20–30 min | — (riferimento: 33,5 MB a 5 h) | 24,5–30,5 MB, picco 46,7 MB |

Il riferimento del server è un solo campione; quello dell'agent ha uptime diverso, quindi il confronto è indicativo. L'agent non ha modifiche in questa review: i valori restano nella fascia della sezione 11.

## Verifiche

- Web: prettier ok; eslint 0 errori (2 warning preesistenti); `tsc` app/test/node ok; vitest 200 file / 1883 test passati.
- `make web-coverage-gate web-budget`: PASS (entry 194 KiB < 350 KiB; chunk lazy < 500 KiB).
- Go: nessuna modifica in questa sessione.
- Dopo Index analysis + Inline Help:
  - `tsc -b` ok;
  - eslint 0 errori (2 warning preesistenti);
  - prettier ok;
  - vitest 203 file / 1914 test passati;
  - `make web-coverage-gate` PASS;
  - `make web-budget` PASS (entry 194.8 KiB < 350; lazy `pages` 313 KiB < 500).
- Template notifiche:
  - Go: `make fmt-check lint vet-tags test coverage-gate` OK (globale 82,2%; server 75,3%, alert 79%, notify 91,4%, i18n 96,6%, watch 99,1%);
  - integration: INT-DESCRIBE-001 (ogni regola builtin e seeded descritta sullo schema reale, EN e IT, zero errori SQL), INT-INCIDENT-001, INT-WATCH-001…003;
  - web: `tsc -b`, eslint, prettier ok; vitest 203 file / 1914 test passati.
- Agent (sezione 11):
  - Go: `make fmt-check lint vet-tags test coverage-gate` OK (globale 82,3%);
  - integration su pg15 e pg18: tutti i test `stat_statements`, INT-PREFILTER-001 e le suite table/index.
- Discrepanze help (sezione 12):
  - web: `tsc -b`, eslint (0 errori), prettier ok; vitest 1916 test passati;
  - server: integration TestIntASH*.
- Deadlock, fuso orario e Captured incidents (sezione 13):
  - Go: `make fmt-check lint vet-tags test coverage-gate` OK (globale 82,4%);
  - integration: server Events/Describe/Notif, agent INT-WATCH-010, watch INT-WATCH-001…004 (pg15 e pg18);
  - web: `tsc -b`, eslint, prettier ok; vitest 205 file / 1925 test; `make web-coverage-gate web-budget` PASS (entry 195,1 KiB, `pages` 317,9 KiB).
- Console in ora di Roma, EXPLAIN, piani, Findings, testata (sezione 14):
  - web: `tsc -b`, eslint (0 errori), prettier ok; vitest 209 file / 1972 test; `make web-coverage-gate web-budget` PASS;
  - controllo live a 1920 su tutte le route (scan timestamp troncati): dopo dev-20261120g restava solo Command audit, corretto in dev-20261120h.
- i18n F0 (sezione 15):
  - web: vitest 210 file / 1998 test; coverage `src/i18n/` 96% (floor 95%), `src/lib/` 96,6%; budget entry 199,7 KiB, `i18n-it` 1,05 KiB;
  - Go: `make fmt-check lint vet-tags test` OK; TestSharedFormatCases e TestRegistryParity PASS.
- i18n F2 (sezione 16):
  - web: prettier, eslint (0 errori), `tsc -b` ok; vitest 211 file / 2001 test; `make web-coverage-gate web-budget` PASS (`src/i18n/` 96,1%, entry 202,1 KiB, `i18n-it` 3,52 KiB).
  - live dev-20261120i a 1920, 15 route: `lang=it`, testata alta 56 px (nessun a capo), nessun testo della shell tagliato (i "tagli" rilevati sono etichette `sr-only` per screen reader).
- Deploy server: dev-20261120g (backup `compose.yml.bak-dev20261120g-205939`), poi dev-20261120h, poi dev-20261120i (backup `compose.yml.bak-dev20261120i-215555`). Rollback: ripristinare il backup e `docker compose up -d`.
- Review completa (sezione 19): Go `make fmt-check lint vet-tags test` OK; web prettier, `tsc -b`, eslint (0 errori, 2 warning preesistenti), `make web-coverage-gate web-budget` PASS (`pages` 267 KiB, echarts 195 KiB), `make i18n-check` OK; test nuovi AXIS-NICE-005, TestSPA_ServesTheGzipCopyToGzipClients, TestAcceptsGzip, TestReadinessCache_PutDropsExpiredEntries.
- Controllo visivo a 1920 dei link Help di sezione (cluster lag, settings, locks, alerts, internals, findings): nessuna sovrapposizione.

## Aperti (prossima sessione)

1. ~~Incidenti nella dashboard~~: fatto (sezione 13). ~~Fuso orario della console~~: fatto (sezione 14.1, 14.6).
2. **Efficienza.** Risolto per l'agent (sezione 11). Restano ~3 MB/min di traffico, da ripartire tra gli altri check se servisse scendere ancora. Il server (44 MiB) non è stato toccato.
3. ~~Decisione sulle linee "CPU count" e "counter reset"~~: tolte (punto 3).
4. Proposte della review (sezione 19): metriche host durante un'interruzione, `GOMEMLIMIT`, `isolate: false` in vitest.
