# Bugfix & enhancement — 02/12/2026

Revisione di pglens su un'istanza reale: `<ip-server>-5432 · 59-dev-synclinic-rizzola`.
- PostgreSQL 13.23, DB `rizzola` (Odoo 14): 1.782 tabelle, ~1.900 indici, 18 GB.
- Codice al commit `cab51a6`.

Ogni punto è stato verificato confrontando cosa mostra pglens (UI `/indexes`, `GET /api/v1/findings`, `GET /api/v1/instances/{id}/index-suggestions`)
con lo stato reale del DB: catalogo, `pg_stats`, `pg_stat_statements`, EXPLAIN ANALYZE e A/B in transazione con ROLLBACK.
Le evidenze lato DB sono sull'host in `/home/ubuntu/docker/docker/docker_odoo/postgres/evidence/` (`ab_pglens*`).

Stato: ✅ 15 punti chiusi o mitigati in `v0.1.0-alpha.12`, deployata sul 59 il 02/12/2026 14:02 UTC; ⏳ aperti 11 e 14. Verifica in fondo.
Secondo giro (sera, dopo l'ottimizzazione di Postgres sul 59): punti 18–24, `v0.1.0-alpha.12-6-ge44aa22` deployata alle 18:21 UTC; ⏳ aperti 11, 14 e 22 (22 richiede una scelta tra D20 e D26).
Terzo giro (03/12): punti 11 e 14 chiusi (`7f82ee3`, deployata sul 59 alle 00:33 UTC), 25–27 chiusi, 8 rimandato, 15 parziale, 22 aperto. Rilascio `v0.1.0-alpha.13`.

## Riepilogo

| # | Tema | Tipo | Gravità | Stato |
|---|------|------|---------|-------|
| 1 | Check `table_columns`: query quadratica, 19 s (timeout 30 s) | prestazioni agent | alta | ✅ |
| 2 | Check `sequences`: stesso schema, 0,5–1 s a giro | prestazioni agent | media | ✅ |
| 3 | pglens analizza le proprie query (finding «Dominant query» su sé stesso) | correttezza | alta | ✅ |
| 4 | `index.duplicate`: un indice parziale `WHERE col_bool` risulta duplicato di uno completo | correttezza | alta | ✅ |
| 5 | Indici mancanti senza `table_columns`: proposte su PK/UNIQUE e tabelle minuscole | correttezza | alta | ✅ via 1 |
| 6 | Inventario troncato: tabelle fuori limite trattate come «grandi», proposta su una tabella temporanea | correttezza | media | ✅ |
| 7 | `col IN (subquery)` trattato come uguaglianza: chiave proposta inutile | qualità suggerimenti | media | ✅ |
| 8 | Colonne non selettive in chiave; ignorati `IS NULL` / `OR` (indici parziali) | qualità suggerimenti | media | ⏸ rimandato (03/12) |
| 9 | «Bassa selettività» calcolata solo da `n_distinct` (ignora la distribuzione) | qualità suggerimenti | media | ✅ |
| 10 | Indice esistente sulla prima colonna già selettivo non considerato; verdetto «strong» a costo zero | qualità suggerimenti | media | ✅ |
| 11 | Tabella di una subquery con lo stesso peso dello statement | UI/metriche | bassa | ✅ |
| 12 | «Indici mai scansionati: 0» su PostgreSQL < 16 | UI | media | ✅ |
| 13 | Righe morte: `autovacuum_vacuum_threshold` mai raccolto, banner perenne | bug | media | ✅ |
| 14 | Prima del primo giro dell'advisor la UI dice «Niente da pulire» | UI | bassa | ✅ |
| 15 | `index.fk_unindexed`: 200 su 5.256, tutti warning, rumore su anagrafiche | qualità finding | bassa | ⚠️ parziale |
| 16 | `txn.high_rollback_ratio` su contatori cumulativi | qualità finding | bassa | ✅ |
| 17 | `config.shared_buffers_low` sulla RAM totale di un host condiviso | qualità finding | bassa | ✅ |
| 18 | Indici mancanti: `(res_id, model)` proposto accanto all'esistente `(model, res_id)` | qualità suggerimenti | media | ✅ |
| 19 | `table.autoanalyze_stale` su tabelle che autovacuum non deve ancora analizzare | qualità finding | bassa | ✅ |
| 20 | A11y: contrasto «Server» nell'header, nome accessibile IT di «Solo piano» | UI | bassa | ✅ |
| 21 | «Bassa selettività» su colonna quasi tutta NULL (`display_type`) | qualità suggerimenti | bassa | ✅ |
| 22 | Fit Full HD violato con dati reali: `/findings`, `/instances/:id/logs`, `/indexes` | UI | bassa | ⚠️ parziale (31/12) |
| 23 | `/unindexed-foreign-keys`: dimensione 466 MB contro 7 GB di `muk_dms_file` | verifica | — | ✅ corretto |
| 24 | `query.total_time_share` su istanza ferma (36 chiamate, 7,5 s in 15 min) | qualità finding | bassa | ✅ |

Verificati e corretti, nessuna azione:
- 5 dei 6 `index.duplicate` (`*_index` contro `*_uniq` identici).
- I 12 `index.redundant_prefix`: predicati, collation e opclass coincidono.
- `function.secdef_no_search_path` su `pganalyze.*`: problema reale del DB, non di pglens (schema e ruolo `pganalyze` rimossi il 02/12 15:23, finding risolti al giro delle 15:48).
- I permessi di `pglens_monitor`: vede 13.856 righe di `pg_stats` su 13.869 e tutto `pg_stat_statements`.

---

## 1. `table_columns`: query quadratica (19 s su 1.782 tabelle)

**Problema.** `internal/check/table_columns.go`, `tableColumnsQuery`:
- La CTE `st` (DISTINCT ON su `pg_stats`, 13.869 righe) viene unita **dentro** la subquery correlata per tabella (`LEFT JOIN st ON ...`).
- Una CTE materializzata non ha indici, quindi per ogni colonna di ognuna delle 1.001 tabelle PostgreSQL rilegge tutta la CTE.

```
SubPlan 2 -> Aggregate (loops=1001)
  -> CTE Scan on st (actual rows=55 loops=13654)      -- 13.654 × 13.869 righe ≈ 189M confronti
Execution Time: 19159.567 ms
```

Nel log PG: `duration: 19913.364 ms execute stmtcache_48369484...: WITH st AS MATERIALIZED (`.

È la prima query del DB per tempo totale. Il timeout del check è 30 s (`Timeout()`): su un DB poco più grande il check va in timeout e non riporta mai. Di conseguenza:
- Tutti i suggerimenti di indice restano a «confidenza bassa / mancano le statistiche delle colonne».
- I falsi positivi del punto 5 (le definizioni degli indici `table_indexes` arrivano dallo stesso check).

**Fix (testato sul DB reale).** Aggregare `st` per tabella una sola volta e unirla con un hash join esterno:

```sql
WITH st AS MATERIALIZED ( ...invariata... ),
stt AS MATERIALIZED (
  SELECT schemaname, tablename,
         pg_catalog.jsonb_object_agg(attname, pg_catalog.jsonb_build_object('n_distinct', n_distinct, 'null_frac', null_frac, 'avg_width', avg_width)) AS cols
    FROM st GROUP BY schemaname, tablename)
SELECT ...,
       COALESCE((SELECT pg_catalog.jsonb_strip_nulls(pg_catalog.jsonb_agg(pg_catalog.jsonb_build_object(
                         'name', a.attname, 'attnum', a.attnum,
                         'type', pg_catalog.format_type(a.atttypid, a.atttypmod),
                         'typlen', t.typlen, 'notnull', a.attnotnull,
                         'n_distinct', stt.cols -> a.attname -> 'n_distinct', 'null_frac', stt.cols -> a.attname -> 'null_frac',
                         'avg_width', stt.cols -> a.attname -> 'avg_width') ORDER BY a.attnum))::pg_catalog.text
                   FROM pg_catalog.pg_attribute a
                   JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
                  WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped), '[]'),
       ...
  FROM pg_catalog.pg_class c
  JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  LEFT JOIN stt ON stt.schemaname = n.nspname AND stt.tablename = c.relname
 WHERE ...
```

Risultato:
- **19.275 ms → 465 ms**.
- Output **identico**: md5 riga per riga, 1001/1001 righe, 0 differenze in entrambe le direzioni.
- `jsonb_strip_nulls` elimina i `null` JSON come prima, quindi le colonne senza statistiche restano senza chiavi.

Inoltre: separare la raccolta delle definizioni indice (`table_indexes`, leggera) dalla raccolta delle statistiche colonne, così un timeout della seconda non toglie la prima (vedi punto 5).

**Test.** Test d'integrazione con molte tabelle/colonne, che verifichi lo stesso output della query attuale e un tempo lineare.

## 2. `sequences`: stesso schema (0,5–1 s a giro, ogni 10 min)

**Problema.** `internal/check/sequences.go`, `sequencesQuery` (`WITH links AS (...)`): la CTE `cols` viene scansionata dentro subplan correlati.

```
-> CTE Scan on cols x   (actual rows=2 loops=1416)
SubPlan 2 -> CTE Scan on cols x_1 (actual rows=2 loops=1000)
Execution Time: 543.698 ms
```

Nel log: `duration: 1017.931 ms execute stmtcache_7714da82...: WITH links AS (`. In `pg_stat_statements` è il queryid `-6666917057905076314`, con 790 ms medi.

**Fix.** Come al punto 1: pre-aggregare `cols` per sequenza o relazione e unirla con un join, non con un subplan correlato. Da misurare.

## 3. pglens analizza le proprie query

**Problema.** `internal/check/stat_statements.go` filtra `pg_stat_statements` solo per `dbid`. Le query dell'agent (`pglens_monitor`) entrano quindi:
- nei grafici e nelle classifiche;
- nelle regole dell'advisor;
- nella coda di analisi degli indici mancanti (dove escono come «catalog»).

Su `rizzola`, un dev quasi idle, 5 delle prime 8 query per tempo totale sono di pglens:

| queryid | Query pglens | Tempo |
|---|---|---|
| -187875210403781454 | `table_columns` | 19,9 s |
| -6666917057905076314 | `sequences` | 2,4 s |
| 7041630704022066965 | stima bloat | 0,95 s |
| -3358630614234648556 | valori delle sequenze | 0,72 s |
| 4970691432070240560 | `pg_total_relation_size`, 2.364 chiamate | 0,57 s |

L'advisor apre `query.total_time_share` («Dominant query», 31%) proprio su `-6666917057905076314`, cioè sulla query `sequences` di pglens.

**Fix.**
- Escludere `userid = (SELECT oid FROM pg_roles WHERE rolname = current_user)` nella raccolta.
- In alternativa, etichettare quelle righe come `pglens` e mostrarle a parte come «overhead del monitoraggio». In ogni caso vanno escluse da regole, pesi e percentuali.

## 4. `index.duplicate`: falso duplicato con indice parziale `WHERE col_bool`

**Problema.** `internal/check/index_stats.go`, `hashNormalizedDefinition`: l'hash usa il testo dalla prima `(` all'**ultima** `)`.

`pg_get_indexdef` scrive le parentesi intorno a un predicato, ma non intorno a una colonna booleana nuda:

```
CREATE UNIQUE INDEX product_tax_period_default_uniq ON public.product_tax_period USING btree (product_tmpl_id) WHERE is_default
CREATE INDEX product_tax_period_product_tmpl_id_index ON public.product_tax_period USING btree (product_tmpl_id)
```

Entrambe diventano `(product_tmpl_id)`, quindi stesso hash. Ne segue:
- finding `index.duplicate` aperto;
- la tab **Pulizia** propone di eliminare `product_tax_period_product_tmpl_id_index` come «Duplicato» del parziale.

Un indice parziale su `is_default` non serve le query senza quel predicato. Qui l'eliminazione sarebbe innocua solo per caso, perché `product_tax_period_lookup_idx` copre la colonna, ma la motivazione è sbagliata. In generale il consiglio è dannoso.

Hanno lo stesso problema `INCLUDE (...)` con la `WHERE` senza parentesi e `NULLS NOT DISTINCT` (PG15+).

`index.redundant_prefix` confronta già `indexPredicate(...)`: le due regole sono incoerenti.

**Fix.** Calcolare l'hash su tutto il testo normalizzato dopo `USING`: metodo, colonne, `INCLUDE`, `NULLS [NOT] DISTINCT`, `WITH (...)`, `WHERE`. In alternativa, aggiungere `indexPredicate` alla chiave di gruppo in `rules_relation.go` (`index.duplicate`).

**Test.** Le coppie `(a)` / `(a) WHERE flag`, `(a) INCLUDE (b)` / `(a)` e `(a) WHERE (b > 0)` / `(a)` non devono risultare duplicate.

## 5. Indici mancanti senza `table_columns`: proposte su PK/UNIQUE e tabelle minuscole

**Problema.** Finché `table_columns` non ha riportato (primo giro dopo l'avvio, o per sempre se va in timeout: punto 1), `internal/server/index_suggestions.go` ricava:
- gli indici esistenti da `index_stats`, che contiene solo i primi 50+50 per dimensione;
- le righe da `table_stats`, anch'esso top-N.

Sono proprio le tabelle piccole e i loro PK a restare fuori, così `buildCandidate` non le scarta. Visto nella UI (13 proposte, «Verifica il carico»):

| Proposta | Realtà |
|---|---|
| `ir_model (id)`, `res_country_region (id)`, `sconto_rimborso_tag (id)` | PK su `id` |
| `ir_module_module (name)` | `ir_module_module_name_uniq` |
| `sync_structure_organisational_unit (uo_type)` | 35 righe, 1 pagina |
| `sync_accesso_bo_giacenza_campioni (data_consegna)` | 22 righe |

Dopo il report di `table_columns` (13:03) sono scomparse tutte: 13 → 7.

**Fix.**
- Con `IndexesComplete[db] == false`, non emettere candidati per tabelle senza metadati, oppure mostrarli in una sezione «non verificabili», nascosta di default.
- Separare la raccolta `table_indexes` (punto 1).
- Come rete di sicurezza: una colonna che è l'intera chiave di un vincolo PK/UNIQUE noto da qualsiasi fonte (anche `pg_constraint` letta a parte) non deve mai generare un candidato.

## 6. Inventario troncato: tabelle fuori limite trattate come grandi

**Problema.** `table_columns` legge al massimo 1.000 tabelle `ORDER BY c.relpages DESC` (`wire.TableInventoryLimit`). Qui le tabelle sono 1.782, di cui 1.448 con `relpages <= 1`, e la 1.000ª ha `relpages = 0`.

In `buildCandidate`, con `InventoryTruncated[db]` vero una tabella assente non viene scartata come `not_table`/`small_table`. L'ordinamento però garantisce che una tabella assente è **più piccola** dell'ultima elencata.

Risultato: proposta su `pgss_before (datname, total_exec_time DESC)`, con note `size_unknown`/`writes_unknown`. È una tabella temporanea creata da una sessione di analisi e ormai inesistente. Una query eseguita una volta non dovrebbe comunque produrre un suggerimento.

**Fix.**
- Salvare i `relpages` minimi dell'inventario. Se una tabella è assente e quel minimo è sotto la soglia `SmallTableRows`, trattarla come `small_table`.
- Valutare una soglia minima di chiamate o di peso per lo statement.

## 7. `col IN (subquery)` trattato come uguaglianza

**Problema.** `internal/indexadvice/parse.go`: per `op.is("in")` emette sempre `KindEq`, che sia una lista di costanti o una subquery.

Il cron Odoo di invio referti filtra `partner_id IN (SELECT res_partner.id FROM res_partner WHERE email_invio_referti IS NOT NULL)`: 395k partner su 402k. pglens ordina le colonne per `n_distinct` e mette `partner_id` **per prima**: `muk_dms_file (partner_id, organizational_unit_id, document_state, active)`, «moderate / high».

A/B sul DB (file `ab_pglens_candidato_20261202-1317.txt`):

| Indice | Dimensione | Cron (7.115 righe) |
|---|---|---|
| nessuno (stato iniziale) | — | 170–281 ms |
| **proposto da pglens** | 19 MB | 192 ms (usato solo in BitmapAnd); forzato: 314 ms, 248k buffer |
| parziale applicato `(organizational_unit_id, data_consolidamento) WHERE document_state='VALIDATA' AND codice_import_esterno IS NULL AND (inviata_email_referto_online IS NULL OR inviata_email_referto_online = false)` | 5 MB | **73 ms** |

**Fix.**
- Emettere `IN (subquery)` come un tipo distinto (semi-join). Non deve essere colonna di testa; al massimo va in coda, o va escluso.
- `IN (lista)` resta `KindEq`.

## 8. Colonne non selettive in chiave; `IS NULL` e `OR` ignorati

**Problema.** Nella stessa proposta del punto 7, `active` (99,99% `true`) e `document_state` (98% `VALIDATA`) diventano colonne chiave. Al contrario:
- `codice_import_esterno IS NULL` (`KindIsNull`) non entra mai in chiave né in un predicato parziale;
- `inviata_email_referto_online IS NULL OR inviata_email_referto_online = false` cade in `or_group` (schema tipico di Odoo per i boolean).

Proprio questi tre predicati sono quelli che rendono efficace l'indice parziale.

**Fix.**
- Raccogliere `most_common_freqs` (o almeno la frequenza massima per colonna) in `table_columns`.
- Escludere dalla chiave le colonne `=` con un valore dominante (≥ 90%) e proporle come predicato `WHERE` di un indice parziale, segnalando «valore dominante: valutare indice parziale».
- Riconoscere `col IS NULL OR col = false` come predicato booleano.

## 9. «Bassa selettività» solo da `n_distinct`

**Problema.** `internal/indexadvice/verdict.go`, `selectivityOf`: con ≤ 20 valori distinti la selettività è «low», poi nota `low_selectivity` e verdetto peggiorato.

`sync_prenotazione.stato` ha 4 valori ma distribuzione sbilanciatissima: ACCETTATA 167.321, APERTA 26.950, ANNULLATA 14.709, **BOZZA 10**. Il cron `sync_portal` cerca proprio `'BOZZA'`.

A/B (`ab_pglens_20261202-1308.txt`): un indice su `stato` porta il cron da **58,8 ms a 0,07 ms** (6.209 → 54 buffer). pglens lo presentava come poco utile.

**Fix.** Con le `most_common_freqs` (punto 8): se esiste un valore con frequenza molto bassa (o la frazione fuori MCV è piccola), usare l'etichetta «dipende dal valore» invece di «low». Il valore non è noto da `pg_stat_statements` (`$1`), ma la distribuzione basta a non scoraggiare.

## 10. Indice sulla prima colonna già selettivo; verdetto «strong» a costo zero

**Problema.** `coverage()` (`suggest.go`) considera coperto un candidato solo se la sua chiave è **prefisso** di un indice esistente. Il caso inverso, un indice esistente su `(a)` con `a` quasi unica e candidato `(a, b, c)`, produce comunque un suggerimento:

| Proposta | Indice esistente | Costo reale |
|---|---|---|
| `mail_activity (res_id, user_id, res_model, summary)`, verdetto **strong / high** | `mail_activity_res_id_index`, `n_distinct` -0,97 | 46 chiamate, **0,04 ms** |
| `sale_order (prenotazione_id, state)`, moderate / high | `tune_sale_order_prenotazione_id` | 30 buffer, 0 righe |
| `sale_order_line (impegnativa, product_id, product_uom_qty)`, moderate / high | `sale_order_line_impegnativa_index` | 1 chiamata, 0,04 ms |

Inoltre `verdictFor` usa solo il rapporto letture/scritture: una tabella senza scritture dà «strong» anche con un peso di 0,0004 ms/s.

**Fix.**
- Se un indice btree esistente ha come prima colonna la prima colonna `=` del candidato e le righe stimate per chiave sono poche (es. ≤ 10), marcare «già servito: estensione marginale».
- Limitare il verdetto in base al peso (ms/s) o al tempo medio.

## 11. Subquery con lo stesso peso dello statement

**Problema.** `muk_dms_file` e `sync_structure_organisational_unit` (tabella di una subquery) avevano entrambe **0,363 ms/s, 22%**, dallo stesso queryid `1466577840224845085`. Le percentuali possono sommare oltre il 100% e la tabella della subquery sembra costosa quanto la principale.

**Fix.** Raggruppare i candidati dello stesso statement («stesso statement di …») e mostrare il peso una sola volta, oppure ripartirlo.

**Risolto (03/12).** Il peso resta un limite superiore e non viene ripartito: quanto un indice sulla tabella della subquery fa risparmiare non si ricava da `pg_stat_statements`. Ogni suggerimento ha ora `shared_with`, l'elenco degli altri suggerimenti (`schema.tabella (colonne)`, calcolato su tutti prima del `limit`) sostenuti da almeno uno degli stessi statement, e la nota `shared_statements`: «i pesi si sovrappongono e non si sommano». Il dettaglio della riga mostra «Stesse query di: …»; l'help del peso lo spiega. Sul 59 (finestra 24 h) 3 queryid sostengono più suggerimenti (`account_move`/`account_move_line`/`product_pricelist_item`/`sync_compensi_compenso`, `sale_order_line`/`sync_accesso_amb`). Test: `TestIDXS044_SharedStatementsAreNamed`, `MISS-UI-022`, golden `IDXE-004`. Verificato sul 59 con `v0.1.0-alpha.12-13-g7f82ee30` (03/12 00:35 UTC): 72 suggerimenti, 7 con `shared_with` nei 2 gruppi attesi; nella riga espansa di `sync_accesso_amb (dataAccesso)` la UI mostra «Stesse query di: public.sale_order_line (product_uom_qty)» e la nota sui pesi sovrapposti.

## 12. «Indici mai scansionati: 0» su PostgreSQL < 16

**Problema.** `internal/server/api_relations.go`, `indexLastScan`: lo stato `never_since_reset` deriva solo da `last_idx_scan`, che esiste da PG16. Su PG13 è sempre `not_available`, quindi la card «INDICI MAI SCANSIONATI» mostra **0**.

Su `rizzola` ci sono **1.042 indici non unici con `idx_scan = 0`** (1,4 GB). `index_stats` legge già `idx_scan` cumulativo su ogni versione.

**Fix.** Su PG < 16 impostare `never_since_reset` quando `idx_scan = 0` (con la data di `stats_reset` nel tooltip). In alternativa mostrare «n/d», non 0.

## 13. Righe morte: `autovacuum_vacuum_threshold` mai raccolto

**Problema.**
- `web/src/lib/deadRows.ts`, `readAutovacuumSettings`, richiede sia `autovacuum_vacuum_threshold` sia `autovacuum_vacuum_scale_factor`.
- `internal/check/settings.go`, `settingsAllowlist`, non contiene `autovacuum_vacuum_threshold`.

Così `source` è sempre `'default'` e la tab Righe morte mostra **per sempre**, su ogni istanza: «Le impostazioni di autovacuum dell'istanza non sono ancora riportate…». Verificato con `GET /api/v1/instances/{id}/settings`: 75 impostazioni, `autovacuum_vacuum_threshold` assente.

**Fix.** Aggiungere all'allowlist:
- `autovacuum_vacuum_threshold`, `autovacuum_analyze_threshold`;
- `autovacuum_vacuum_insert_threshold` e `autovacuum_vacuum_insert_scale_factor` (PG13+);
- `autovacuum_freeze_max_age`.

Valutare anche i `reloptions` per tabella (oggi dichiarati non raccolti).

**Test.** Un test che leghi le chiavi lette dalla UI all'allowlist dell'agent, per evitare future divergenze.

## 14. Prima del primo giro dell'advisor: «Niente da pulire»

**Problema.** Con l'agent appena avviato, i finding hanno `first_seen` 13:06:11 e la pagina era delle 13:02. La tab Pulizia mostrava «Niente da pulire — Nessun indice è non valido, duplicato, ridondante o inutilizzato» e `/findings` era vuoto. Quattro minuti dopo i candidati erano 17 (95 MiB). Lo stato «non ancora valutato» non si distingue da «tutto pulito».

**Fix.** Esporre l'ora dell'ultimo giro dell'advisor per istanza. Senza un giro, mostrare «Advisor in attesa del primo giro».

**Risolto (03/12).** Migrazione `0044_advisor_ran_at.sql` (`instances.advisor_ran_at`); l'engine la scrive a fine giro di ogni istanza (`Store.MarkEvaluated`, anche quando il giro non trova nulla; non se lo snapshot fallisce). `GET /api/v1/instances/{id}` espone `advisor_ran_at` (null fino al primo giro). La tab Pulizia, senza candidati e con indici riportati, mostra «Advisor in attesa del primo giro» invece di «Niente da pulire»; con candidati (es. indici non validi) aggiunge la nota che duplicati, ridondanti e inutilizzati arrivano dopo il primo giro. Test: `TestRun_ResolvesOnlyRulesThatRanForThisInstance`, `TestRun_LoadErrorStopsPass`, `TestINTADV004`, `TestAPI_Instance_WithDB`, `TestAPI_MockPool_Instance_Found`, `CLEAN-UI-014`, `CLEAN-UI-015`. Verificato sul 59 (03/12): dopo il deploy delle 00:33:37 UTC `advisor_ran_at` è null e la tab Pulizia mostra la nota «L’advisor non ha ancora valutato questa istanza…»; al primo giro (00:48:37 UTC, 15 min dopo l'avvio) `advisor_ran_at` vale 00:48:37 e la nota sparisce.

## 15. `index.fk_unindexed`: 200 su 5.256, tutti warning

**Problema.** `internal/check/fk_indexes.go` limita i fact a 200 (`fkUnindexedFactLimit`), ordinati per dimensione della tabella. Su `rizzola` le FK senza indice sono **5.256**: 508 sopra i 10 MB, quindi i 200 riportati sono tutti `warning`.

**2.749** puntano ad anagrafiche che non vengono mai cancellate (`res_users`, `res_company`, `res_currency`, `uom_uom`, `res_country`, `res_lang`, con `n_tup_del = 0`). Sono i `create_uid`/`write_uid`/`company_id` di Odoo: rumore.

**Fix.**
- La gravità deve considerare anche le cancellazioni e gli update della chiave della tabella **referenziata** (da `table_stats`) e l'azione `ON DELETE`.
- Raggruppare per tabella referenziata.
- Mostrare «200 di 5.256» quando il fact è troncato.

## 16. `txn.high_rollback_ratio` su contatori cumulativi

**Problema.** `internal/check/database_stats.go` (riga ~99) emette `pg_xact_rollback_ratio` come gauge calcolato sui contatori cumulativi dal `stats_reset`, non sulla finestra come le altre regole. Eppure `pg_xact_commit_total` e `pg_xact_rollback_total` sono già raccolti come counter.

Su Odoo il valore è strutturalmente alto: 27% su `rizzola`, 34% su `postgres`, perché i cursori chiudono con rollback. Un picco o un recupero recente non si vedono.

**Fix.** Calcolare il rapporto sui delta della finestra dei due counter; soglia configurabile per istanza; nota nella guida sui framework che chiudono in rollback.

## 17. `config.shared_buffers_low` sulla RAM dell'host

**Problema.** `rules_config.go`: `shared_buffers < 15% * mem`. `usableMemory` usa il limite cgroup se presente, altrimenti la RAM dell'host. Qui il container non ha limiti: la soglia è il 15% di 15 GiB, ma la RAM è condivisa con ~20 container, e `shared_buffers = 2 GB` (13%) fa scattare il warning.

**Fix.** Mostrare nel messaggio la RAM di riferimento e la sua origine (host o cgroup). Senza limite cgroup, abbassare la gravità a info con una nota «host condiviso?» e permettere una RAM di riferimento per istanza.

---

## Verifica dopo il deploy (`v0.1.0-alpha.12`)

Immagini costruite in locale (`make build-images` con `VERSION=v0.1.0-alpha.12`), caricate con `docker save | ssh docker load`, `compose.yml` di `server/` e `agent/` aggiornati. Backup: `compose.yml.bak-alpha11-20261202-1402`. Evidenze JSON prima/dopo: `/home/ubuntu/pglens/evidence-alpha12/`. Rollback: ripristinare i due file e `docker compose up -d --pull never`.

Commit: `fc03704` (1, 2), `2e3de9c` (3), `fdf4d26` (4, 12, 13), `a9780c5` (15, 16, 17), `ae6b0f5` (6–10), `76cc285`, `03019a7` (docs).

| # | Prima (alpha.11) | Dopo (alpha.12) |
|---|---|---|
| 1 | `table_columns` dell'agent: 20.065 ms (max 20.217) | 664 ms |
| 2 | `sequences`: 696 ms (max 1.018) | 265 ms |
| 3 | `query.total_time_share` su una query di analisi (20 s, 1 chiamata) | punta al cron Odoo `1466577840224845085`; le query di `pglens_monitor` sono escluse |
| 4 | 6 `index.duplicate` (incluso `product_tax_period_default_uniq` parziale) | 5, i duplicati veri |
| 5–10 | 17 proposte di indice (24 h): `sale_order`, `mail_activity`, `sale_order_line`, `pgss_before`, `f` (tabella temporanea), `res_groups_website_menu_rel`, `ir_*`, `muk_dms_file (partner_id, …)` | 5 proposte: `muk_dms_file (data_consolidamento)` con nota `dominant_value`, `payment_transaction (state, date)` «skewed» + `low_impact`, 2 su `ir_attachment` e 1 su `muk_dms_file (organizational_unit_id)` con `low_impact` (tutte «moderate») |
| 12 | 50/50 indici `not_available` | 23 `never_since_reset`, 27 `not_available` (scansionati, ora ignota prima di PG16) |
| 13 | `autovacuum_*_threshold` mai raccolti | raccolti (`setting`, 14:08) |
| 15 | 200 `index.fk_unindexed` warning; gauge 200 | 61 warning + 139 info; prima le FK verso tabelle con cancellazioni; gauge `pg_fk_unindexed` = 5.256 |
| 16 | `txn.high_rollback_ratio` su `rizzola` (26,9%) e `postgres` (24,5%) cumulativi | nessuno: nelle ultime 24 h il rollback è 0,3% |
| 17 | `config.shared_buffers_low` warning, «sotto il 15% della memoria utilizzabile» | info: «2.0 GiB … memoria dell'host (15.6 GiB). L'istanza non ha un limite di memoria …» |

Residui:
- 8: `IS NULL` e il gruppo `OR` di Odoo (`col IS NULL OR col = false`) non entrano ancora in un predicato parziale. La proposta `muk_dms_file (data_consolidamento)` resta: l'indice parziale `tune_muk_dms_file_invio_email` ha `document_state = 'VALIDATA'`, che pglens non può provare dal testo normalizzato (`$2`).
- 15: niente raggruppamento per tabella referenziata e niente «200 di 5.256» nella UI (il gauge però conta tutte le FK). Aggiornamento 03/12: la nota «elencate 200 di 5.256» c'è dal punto 25; resta solo il raggruppamento per tabella referenziata.
- 5: nessun cambio al fallback senza inventario; con il punto 1 l'inventario arriva al primo giro (0,5 s invece di 19 s).
- 11 e 14: non fatti (richiedono API nuove: raggruppamento per statement, ora dell'ultimo giro dell'advisor). Aggiornamento 03/12: fatti in `7f82ee3`.
- 8 (03/12): pglens non propone indici parziali in nessun caso (`Suggestion` non ha un predicato `WHERE`): `IS NULL` e il gruppo `OR` di Odoo servono solo con una proposta parziale, quindi il residuo è una funzione nuova (campo API, DDL, verifica HypoPG con `WHERE`, UI), non una correzione.
- 8, decisione del 03/12: **rimandato**. Peso su `rizzola`: lo schema Odoo `(col IS NULL OR col = $n)` è in 133 SELECT su 2.848 (6,8 % del tempo);
  con Postgres ottimizzato il collo di bottiglia del 59 è Odoo (`workers = 0`), non il DB. Stima se ripreso: livello A, solo `IS NULL`/`IS NOT NULL`
  letterali (verificabili con HypoPG anche con piano generico; predicato strutturato nell'agent, mai SQL libero; API, UI, test), ~4–5 giorni-uomo;
  livello B, anche `IS NULL OR = $n` e uguaglianze, che richiede i valori di esecuzioni recenti (su PG13 il piano generico non prova il predicato), +3–4 giorni.
- `table.autoanalyze_stale` 2 → 1 e `query.total_time_share` sul cron C1 sono variazioni del carico, non dei fix.

---

## Secondo giro (sera 02/12/2026, dopo l'ottimizzazione di Postgres)

Contesto: sul 59 Postgres è stato ottimizzato (`shared_buffers` 2 GB, `work_mem` 16 MB, 17 indici `tune_*`, VACUUM FULL 21→18 GB, shm 1 GB) e Mongo portato a 9. Ricontrollate tutte le sezioni contro il DB (`pg_settings`, `pg_stat_user_tables`, `pg_stats`, `pg_indexes`, `pg_stat_statements`).
Confermati senza differenze: `/settings` (89 parametri, 0 differenze; `shared_buffers` `pending_restart` è vero perché `postgresql.conf` dice ancora 128MB mentre la riga di comando dice 2GB), `/tables` (live/dead uguali), `index.redundant_prefix` 12/12, `index.unused` 36 (storico < 7 giorni, PG13), logs/classes, ASH, statements, autovacuum (nessun run registrato, coerente col csvlog).

### 18. Colonne di uguaglianza in qualsiasi ordine
`WHERE model = $1 AND res_id = $2` riceveva la proposta `(res_id, model)` anche con l'indice `(model, res_id)`: la copertura confrontava le colonne in ordine. Ora l'insieme delle colonne di uguaglianza iniziali copre in qualsiasi ordine (`eqLeadSet`, `btreeCovers`), test IDXS004c/d. Commit `c52a298`.

### 19. `table.autoanalyze_stale` prima che autovacuum debba analizzare
Prima: 4 tabelle con 2–9 modifiche (sotto la soglia di 50). Primo fix (`c52a298`): soglia `autovacuum_analyze_threshold`. Al giro successivo `sign_request_item_value` (72 modifiche su 269 righe, autovacuum la analizza a 50 + 10% × 269 = 77) era ancora segnalata. Fix `08ff95a`: il finding scatta oltre il trigger completo `threshold + scale_factor × righe` e oltre il 20%; i parametri per tabella non sono letti. README e help aggiornati.

### 20. Accessibilità
axe (serious/critical, EN e IT, 11 pagine): `Header.tsx` «Server» con `opacity-70` (3,93:1) → `font-normal`; IT `queries.explain.runPlanOnly` «Esegui solo il piano» non conteneva il testo visibile «Solo piano» → «Esegui solo piano», help con `{{ui:…}}`. Dopo il deploy `c52a298`: 0 violazioni in EN e IT. Commit `c52a298`.

### 21. Selettività con NULL
`account_move_line.display_type`: `null_frac` 0,9989, un solo valore (`line_note` sullo 0,11% delle righe) → etichetta «low» e nota `low_selectivity`. Un'uguaglianza non trova mai NULL: ora l'etichetta usa i distinti equivalenti `distinti / (1 − null_frac)` (882 → «medium»), e la regola «skewed» confronta le quote sulle righe non NULL. Test `TestIDXS015_NullsExcludedFromSelectivity`. Commit `76add01`.
Valutato, nessuna modifica: le proposte su colonne costanti (`res_country_city.active`, `sync_prenotazione.active`, tutte `t`) restano con `low_selectivity` e verdetto basso: dal testo normalizzato (`$1`) pglens non sa se lo statement cerca il valore raro.

### 22. Fit Full HD con dati reali (parziale)
Invariante I-13 (`web/e2e/fullhd_routes.ts`: tabella da 20 righe e pager senza scrollbar a 1920×1080/950). Con i dati del 59:
- `/findings`: +589 px a 1080 (righe da 51–71 px: badge e oggetto su due righe).
- `/instances/:id/logs`: +4.664 px (100 righe, `LOGS_PAGE_LIMIT = 100`, più il riepilogo per classe).
- `/indexes?tab=indexes`: +26 px a 1080, +156 a 950.
Il test e2e passa sul seed (righe su una riga, pochi log). Misura a 1920×950: `/findings` tabella da y=271, 20 righe da 51–71 px; logs tabella da y=382, righe da 45–53 px.
Conflitto di design: D20 (titolo mai tagliato, oggetto su due righe; messaggio log su due righe) contro D26/I-13 (20 righe e pager senza scrollbar). Anche con righe su una riga (~35 px) `/findings` a 950 sfora di ~100 px e i log (20 righe) di ~200 px; il fit richiede righe compatte (~25 px) o meno righe. Serve una decisione di prodotto: righe compatte a una riga con tooltip (D20 rivisto), o pagine `logs`/`findings` esentate dalla regola verticale come i grafici.

**31/12.** `logs` è esente dalla regola verticale (`kind: charts`, 100 righe per pagina). Per `/findings` resta D20: il titolo non si taglia e la pagina scorre quando le righe vanno su due linee (`docs/LIMITS.md` §18). Le righe compatte restano una scelta di prodotto.

### 23. Dimensione nelle FK senza indice (verificato, corretto)
`muk_dms_file`: pglens 444 MiB contro 6,95 GB di `pg_total_relation_size`. Differenza = TOAST (6,2 GB) e indici. La scansione della tabella referenziante durante il controllo della FK legge solo l'heap (`relpages`), quindi il numero mostrato è quello giusto per il costo.

### 24. `query.total_time_share` su un'istanza ferma
Alle 18:05 UTC «Dominant query» (warning) su `-3731636018730765314`: 36 chiamate, media 208 ms, 7,5 s in 15 minuti = 30,5% del totale perché l'istanza era quasi ferma. La quota da sola non basta: ora lo statement deve anche occupare almeno il 5% di un backend nella finestra (45 s su 15 min). La rampa PERF-2 (210 s) resta segnalata. Test `TestRule_query_total_time_share_QuietWhenIdle`, integrazione aggiornata (70 s), README e help EN/IT. Commit `e44aa22`.

### Altri finding del giro (dati reali, nessun difetto)
- `query.slow_mean` e `query.total_time_share` su `1341842679005666416`: è la query della rampa PERF-2 del simulatore (215 chiamate, media 980 ms).
- `table.seq_scan_heavy` su `sync_compensi_compenso` e `sync_privacy_acquisition`: tassi bassi (0,007–0,01/s) senza scansioni di indice nell'ultima raccolta; info, volatile.
- `txn.high_rollback_ratio` 22,5% su 24 h: include i ROLLBACK delle letture in sola lettura (simulatore `DbRo`/`db-ro.sh`, `exec_*` di pglens).

- `config.shared_buffers_low` (info): 2 GiB sono il 12,8% dei 15,6 GiB dell'host, sotto il 15%; il testo avverte che l'host è condiviso. Corretto.
- `pending_restart` di `shared_buffers` (pagina Settings, nessun finding): `source = command line` (2 GB) e `postgresql.conf` con 128MB (`pg_file_settings.applied = f`, «setting could not be applied»). Postgres alza il flag anche quando il valore del file non vincerebbe mai sulla riga di comando: un riavvio con lo stesso `command` resta a 2 GB. Mostrarlo com'è è corretto; una regola «riavvio pendente» su questo flag darebbe un falso positivo, quindi nessuna modifica.
- `index.duplicate` 5/5 verificati sul catalogo: coppie `*_index` (non unico) + `*_uniq`/`*_unique` (unico) sulla stessa colonna, nessuna parziale. Sono gli `index=True` dei campi Odoo affiancati ai vincoli `_sql_constraints`: il drop del non unico va fatto nel modulo (`index=False`), altrimenti l'aggiornamento del modulo lo ricrea.
- `txn.high_rollback_ratio` 23,8% alle 20:06 UTC: stessa causa (ROLLBACK delle letture del simulatore).
- `query.total_time_share` assente alle 20:06 UTC con l'istanza poco carica: la soglia del punto 24 tiene.
- `index.unused` (03/12 00:30 UTC): 32 finding `degraded` «index usage history is shorter than 7 days». Corretto: su PG13 non c'è `last_idx_scan` e `stats_reset` di `rizzola` è del 30/11 09:30 UTC, quindi `idx_scan = 0` non copre ancora la finestra di 7 giorni; il verdetto arriva dal 07/12 09:30 UTC. Il punto 12 regge: `/indexes` dà `never_since_reset` a 217 dei primi 500 indici.
- Sonda `pg_stat_database` del watcher annullata una volta (22:25:18 UTC, carico RC): `statement_timeout` di 400 ms della connessione ASH, ripresa al tick successivo (`watch: probe recovered`). Comportamento previsto.

### 25. FK senza indice: lista troncata senza avviso (risolto)
`fk_indexes` invia al massimo 200 fact (`fkUnindexedFactLimit`): sul 59 le FK senza indice sono **5.256** (`pg_fk_unindexed`), quasi tutte `create_uid`/`write_uid` di Odoo verso `res_users`. L'ordinamento (tabelle referenziate con DELETE, poi dimensione) mette in testa tutte le 61 warning (verificate: 61 anche con la query sul DB), quindi i finding importanti ci sono. Ma `/findings` e la tab degli indici mancanti mostrano 200 righe senza dire che sono le prime 200 di 5.256: l'unico segnale è l'evento `cardinality_truncated` (29 per `fk_indexes`, più `table_columns` e `stat_statements`). Correzione: il check mette su ogni fact il totale del database (`unindexed_total`, dal `count(*) OVER ()` che c'era già); la regola lo porta nell'evidence del finding; il pannello Indici mancanti mostra una nota per database («Chiavi esterne di rizzola: elencate 200 di 5.256», con il criterio nel tooltip) e la guida (`indexes#missing-foreign-keys`) spiega il limite. Il totale non si legge dalla metrica `pg_fk_unindexed` perché lo snapshot dell'advisor carica le metriche senza la colonna `datname` (serie di database diversi con le stesse label si sovrascrivono: oggi nessuna regola legge metriche per database, ma è un limite da ricordare). Test: `TestFKIndexes_ReportsUnindexedForeignKeys`, `TestFKUnindexedRule`, IDX-AN-010, MISS-UI-020/021.
- `table.autoanalyze_stale` su `sign_request_item_value` sparito dopo `08ff95a` (verificato alle 18:05 UTC).

Deploy: `v0.1.0-alpha.12-1-gc52a298` (17:11 UTC), `v0.1.0-alpha.12-3-g76add01` (17:46), `v0.1.0-alpha.12-4-g08ff95a` (17:50), `v0.1.0-alpha.12-6-ge44aa22` (18:21). Backup `compose.yml.bak-alpha12-20261202-1711`, `.bak-c52a298-20261202-1746`, `.bak-76add01-20261202-1750`, `.bak-08ff95a-20261202-1820` in `server/` e `agent/`. `make test-integration` verde su `e44aa22`.


### 26. `query.regression` critica su due esecuzioni a cache fredda (risolto)
Finding critical alle 20:36 UTC: `SELECT account_move_line.id … unaccent(name) like unaccent($2)` (queryid 6796598968212437476), media 6.947,8 ms contro una baseline di 172,4 ms (40,3×). Nella finestra di 15 minuti le chiamate erano **2**: 12,47 s e 1,44 s, 8 minuti dopo un carico pesante. A caldo la stessa query impiega 0,18 s (`EXPLAIN ANALYZE`, 34.809 buffer tutti in cache); nella finestra `shared_blks_read` = 44.035 (344 MB riletti dal disco). Il piano non era cambiato: la rimedio proposto («confronta il piano con lo storico») portava fuori strada.
Correzione: la regola chiede almeno `regressionMinCalls = 5` chiamate nella finestra; l'evidence riporta `calls` e `min_calls`. Il testo diceva «media di sette giorni» ma la baseline è la mediana (`loadBaseline`, `percentile_cont(0.5)`): corretto in en/it. Guida (`query-performance`, `findings`) aggiornata. Test: `TestRule_query_regression_QuietWithFewCalls` con i numeri reali.

### 27. Testi inglesi nella console italiana (risolto)
Scansione delle 73 rotte Full HD in italiano (`PGLENS_LANG=it`), righe con parole inglesi:
- piè di tabella «1–20 di 270 missing indexes»: 22 tabelle passavano a `DataTable` un `scope` letterale inglese (`findings`, `rules`, `events`, …).
  La regola ESLint `pglens/no-literal-string` esentava ogni `scope="…"` per non segnalare `<th scope="col">`. Ora esenta solo
  `col`/`row`/`colgroup`/`rowgroup`; i nomi vanno da `shell.table.scope.*` (en/it). Test UI-I18N-007-02.
- nota del server in Indici mancanti «The table list of a database reached the agent's limit of 1000 tables…»: le 4 note di
  `buildIndexSuggestions` vengono ora dal catalogo `index_suggestions.{en,it}.json` nella lingua di `X-Pglens-Lang` (senza header: inglese,
  come prima). Test IDXE010 anche in italiano.
- Restano in inglese per scelta (piano 006, testo libero): errori di PostgreSQL e messaggi di rifiuto dell'agente nell'audit dei comandi
  (`exec_explain.go`: «explaining a DELETE statement needs the privilege…», «EXPLAIN ANALYZE needs a value for each of its 2 parameters…»), log, SQL.

Verificato anche, dopo il deploy di `12edaaf`: evidence `unindexed_total = 5256` sui 200 finding `index.fk_unindexed`, nota UI «Chiavi esterne di
rizzola: elencate 200 di 5.256»; `query.regression` su 6796598968212437476 non più aperta (l'unica aperta, alle 21:40 UTC, è `UPDATE ir_cron`
1683936819692535703 con 9 chiamate, 106 ms contro 0,05 ms di mediana: la riga di `ir_cron` contesa dai worker di Odoo durante il carico RC).
