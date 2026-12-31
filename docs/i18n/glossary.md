# Glossario della console (piano 006, D8)

Una sola traduzione per termine, in tutte le aree. Chi traduce un'area legge questo file prima; un termine nuovo si aggiunge qui.

## Restano in inglese

vacuum, autovacuum, analyze, WAL, checkpoint, deadlock, ctid, xmin, xid, LSN, TOAST, bloat, HOT, agent (componente pglens: "l’agent", "dell’agent"), `pg_*` (viste, funzioni, estensioni), nomi dei setting (`work_mem`, `track_activity_query_size`, …), SQL, identificatori, queryid, backend, wait event, Wait events, lag, slot, standby, failover, switchover, Readiness, Alert (invariabile), pglens, TimescaleDB, PostgreSQL, Full HD, UTC, nomi delle classi di log (`lock.deadlock`, …), MCP.

## Traduzioni

| Inglese | Italiano |
|---|---|
| Fleet | Flotta |
| Cluster | Cluster |
| Instance / Server | Istanza / Server |
| Instance overview | Panoramica istanza |
| Database | Database |
| Monitoring | Monitoraggio |
| Alerting | Alert |
| Alerts | Alert |
| Alert rules | Regole di alert |
| Silences / silence | Silenziamenti / silenziamento |
| Events | Eventi |
| Findings / finding | Segnalazioni / segnalazione |
| Slowest queries | Query più lente |
| Query performance | Prestazioni delle query |
| Index analysis | Analisi degli indici |
| Locks and activity | Lock e attività |
| lock | lock |
| Settings | Impostazioni |
| Preferences | Preferenze |
| Inline Help / User guide | Guida / Guida utente |
| statement | statement |
| session | sessione |
| primary | primario |
| standby | standby |
| replay lag | ritardo di replay |
| permission tier | livello di permessi |
| step (grafici) | passo |
| metric | metrica |
| finding / findings | segnalazione / segnalazioni |
| rule | regola |
| severity | gravità |
| mute / muted | silenzia / silenziato |
| plan (query) | piano |
| capture / captured incidents | cattura / incidenti catturati |
| shape (piano) | forma |
| Unchanged / Changed / Added / Removed | Invariato / Modificato / Aggiunto / Rimosso |
| Rank by… | Classifica per… |
| foreign key | chiave esterna |
| sequence | sequenza |
| subscription | sottoscrizione |
| quota | quota |
| blocking tree | albero di blocco |
| Locks & activity | Lock e attività |
| lock mode | modalità di lock |
| freeze (wraparound) | congelamento |
| Cancel query / Terminate backend | Annulla query / Termina backend |
| idle in transaction | idle in transaction |
| xmin holder | xmin holder (con spiegazione) |
| replication | replica |
| time range | intervallo di tempo |
| Last hour / Last N hours / Last N days | Ultima ora / Ultime N ore / Ultimi N giorni |
| refresh | aggiornamento (verbo: Aggiorna) |
| search | cerca |
| rows per page | righe per pagina |
| Previous / Next | Precedente / Successiva |
| sign in / sign out | accedi / esci |
| copy / copied | copia / copiato |
| stale data | dati non aggiornati |
| no data | nessun dato |
| retry | riprova |
| down / up | non raggiungibile / attivo |
| severity: critical, warning, info | critico, avviso, info |
| Service (sqlcommenter tag) | Servizio |
| Endpoint | Endpoint |
| Processes | Processi |
| Autovacuum runs | Esecuzioni di autovacuum |
| Tuning workbook / Workbooks | Quaderno di tuning / Quaderni |
| hourly rollup / hourly averages | rollup orario / medie orarie |
| MCP server | Server MCP |
| tab (pagine) | scheda nelle etichette, tab nella guida |
| tile (riepilogo) | scheda o tile |
| firing / pending / resolved (alert) | in corso / in attesa / risolto |
| scope | ambito |
| remediation | correzione |
| sidebar | barra laterale |
| reset (statistiche, contatori) | azzeramento |
| history (dati conservati) / history (elenco di piani, eventi) | storico / cronologia |
| retention | conservazione |
| edge (topologia) | collegamento |
| confidence | affidabilità |
| unique (indice) | univoco |
| unindexed foreign keys | chiavi esterne senza indice |
| delete (righe) / drop (oggetti) | cancellare / eliminare |
| constraint | vincolo |
| flag | flag |
| source (dei dati) | fonte |
| target (dell’agent) | target |

La guida cita un'etichetta della console con `{{ui:chiave}}`, mai scritta a mano: così segue la lingua (test I18N-007). I tipi di evento hanno lo stesso titolo della pagina Eventi (test HELP-012).

## Stile

- Frasi brevi, seconda persona implicita ("Apri…", non "Apri tu…"), niente "lei".
- Apostrofo tipografico `’` come nei testi inglesi.
- Le etichette brevi non superano di oltre il 35% l'inglese (guardia `en-XA`); se servono più parole si accorcia.
