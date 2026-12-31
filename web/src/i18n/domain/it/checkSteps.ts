import type { DomainTexts } from '../../domainTypes'

export const checkSteps: DomainTexts['checkSteps'] = {
  'query.regression': [
    'Leggi lo statement in pg_stat_statements: mean_ms è la sua media dall’ultimo azzeramento; la segnalazione confronta la media recente con quella dei sette giorni precedenti.',
    'Confronta il piano attuale (EXPLAIN qui sotto) con quelli conservati in Prestazioni delle query › Cronologia dei piani: di solito una regressione si spiega con un ordine di join diverso, una scansione sequenziale al posto di una su indice o un indice perso.',
    'Controlla se le tabelle lette sono cambiate molto dall’ultimo analyze: statistiche vecchie portano il planner a un piano peggiore.',
    'EXPLAIN ANALYZE esegue lo statement: usalo solo per una SELECT, meglio su uno standby, e solo dentro la transazione in sola lettura.',
  ],
  'query.slow_mean': [
    'Leggi lo statement in pg_stat_statements: mean_ms e calls dicono quanto è lento e quanto è frequente.',
    'Leggi il suo piano: cerca scansioni sequenziali di tabelle grandi, sort o hash che scrivono su disco e nested loop su molte righe.',
    'temp_blks_written sopra zero significa che scrive su disco; shared_blks_read molto più alto di shared_blks_hit significa che legge da disco.',
  ],
  'query.total_time_share': [
    'I primi statement per tempo totale di esecuzione mostrano la quota che prende questo.',
    'Una quota alta con un tempo medio basso dipende dal numero di chiamate: controlla se l’applicazione lo esegue più spesso del necessario.',
    'Una quota alta con un tempo medio alto dipende dallo statement stesso: leggi il suo piano.',
  ],
  'query.temp_bytes_high': [
    'temp_per_call è quanto una chiamata scrive in media nei file temporanei; confrontalo con work_mem.',
    'Nel piano, un nodo Sort o Hash che scrive su disco mostra "Sort Method: external merge" o "Batches" sopra 1 in EXPLAIN ANALYZE.',
    'Aumentare work_mem solo per questo statement (SET LOCAL nella sua transazione) è più sicuro che aumentarlo per tutta l’istanza.',
  ],
  'query.cache_miss_high': [
    'hit_pct è la quota di blocchi trovati negli shared buffers; un valore basso significa che lo statement legge da disco.',
    'Confronta la dimensione delle tabelle lette con shared_buffers: la scansione di una tabella più grande della cache legge sempre da disco.',
    'Un indice che riduce le righe lette di solito aiuta più di una cache più grande.',
  ],
  query: ['Leggi lo statement in pg_stat_statements e il suo piano.'],
  'table.dead_tuples_high': [
    'dead_pct è la quota di righe morte; last_autovacuum dice quando autovacuum ha pulito la tabella l’ultima volta.',
    'Se autovacuum è passato ma le righe morte restano, una transazione lunga o una sessione idle in transaction trattiene un vecchio snapshot: guarda le sessioni qui sotto.',
    'Se autovacuum non passa da molto, controlla le sue impostazioni sulla tabella e se i worker di autovacuum sono occupati su altre tabelle.',
  ],
  'table.never_autovacuumed': [
    'last_autovacuum vuoto e autovacuum_count 0 lo confermano; n_dead_tup dice se la tabella ne ha bisogno.',
    'Una tabella modificata di rado può non raggiungere mai la soglia di autovacuum; una molto modificata indica che autovacuum è disattivato per la tabella (reloptions) o per l’istanza.',
  ],
  'table.autoanalyze_stale': [
    'n_mod_since_analyze sono le righe cambiate dall’ultimo analyze; rispetto a n_live_tup dicono quanto sono vecchie le statistiche.',
    'Statistiche vecchie portano il planner a stime sbagliate delle righe: confronta righe stimate ed effettive nell’EXPLAIN ANALYZE di una query su questa tabella.',
  ],
  'table.wraparound_risk': [
    'xid_age è la distanza della tabella dall’ultimo congelamento; a autovacuum_freeze_max_age autovacuum forza un vacuum aggressivo, a circa 2 miliardi l’istanza smette di accettare scritture.',
    'Un vacuum già al lavoro compare in pg_stat_progress_vacuum; se non ce n’è nessuno, cerca che cosa lo blocca (transazioni lunghe, transazioni preparate, slot di replica).',
  ],
  'table.seq_scan_heavy': [
    'seq_scan e seq_tup_read rispetto a idx_scan mostrano come viene letta la tabella; su una tabella grande molte scansioni sequenziali costano.',
    'Trova gli statement che la leggono (seconda query) e leggi il loro piano: la causa abituale è un indice mancante sulle colonne filtrate.',
  ],
  'table.bloat_high': [
    'L’advisor stima il bloat dalle statistiche; confronta la dimensione della tabella con le sue righe vive.',
    'Per un valore misurato usa pgstattuple_approx (estensione pgstattuple): legge la tabella, quindi eseguila fuori dalle ore di punta.',
    'Il bloat ritorna se le righe morte non vengono pulite in tempo: controlla anche righe morte e storico di autovacuum.',
  ],
  'index.bloat_high': [
    'L’advisor stima il bloat dalle statistiche; pgstatindex (estensione pgstattuple) lo misura: avg_leaf_density molto sotto 90 indica un B-tree con bloat.',
    'REINDEX CONCURRENTLY lo ricostruisce senza bloccare le scritture.',
  ],
  'index.unused': [
    'idx_scan sono le scansioni dall’azzeramento delle statistiche: controlla stats_reset, un azzeramento recente fa sembrare inutilizzato ogni indice.',
    'Le scansioni su uno standby sono contate solo lì: esegui la stessa query su ogni standby prima di eliminarlo.',
    'Un indice che garantisce un vincolo di unicità o di chiave primaria (indisunique, indisprimary) serve anche senza scansioni.',
  ],
  'index.invalid': [
    'indisvalid false: un CREATE INDEX CONCURRENTLY o un REINDEX CONCURRENTLY è fallito o è ancora in corso; il planner ignora l’indice ma le scritture lo aggiornano comunque.',
    'Una costruzione in corso compare in pg_stat_progress_create_index; se non ce n’è nessuna, elimina l’indice e ricrealo.',
  ],
  'index.duplicate': [
    'Indici con la stessa definizione (stesse colonne, metodo e predicato) fanno due volte lo stesso lavoro: ogni scrittura li aggiorna entrambi.',
    'Tieni quello che sostiene un vincolo, se c’è, ed elimina l’altro.',
  ],
  'index.redundant_prefix': [
    'Un indice le cui colonne sono le prime di un altro indice è coperto da quest’ultimo per quasi tutte le query.',
    'Prima di eliminarlo controlla che non sia unique e che la sua dimensione minore non conti per una query frequente.',
  ],
  'index.divergence': [
    'Esegui la query su questa istanza e su quella indicata nella segnalazione: le definizioni sono diverse o l’indice esiste solo su una.',
    'Un failover sull’altra istanza cambia i piani delle query che lo usano.',
  ],
  'index.fk_unindexed': [
    'Una chiave esterna senza un indice che inizi con le sue colonne obbliga ogni delete o modifica della chiave nella tabella referenziata a scandire la tabella che la referenzia; un indice non valido o parziale non aiuta.',
    'Crea un indice sulle colonne della chiave esterna (CREATE INDEX CONCURRENTLY).',
  ],
  'partition.default_has_rows': [
    'Le righe di una partizione di default non appartengono a nessun intervallo dichiarato: collegare più avanti una partizione per loro obbliga a scandirle e spostarle.',
  ],
  'partition.future_missing': [
    'I limiti dell’ultima partizione mostrano fin dove esistono le partizioni; le righe oltre l’ultimo limite finiscono nella partizione di default o falliscono.',
  ],
  'partition.parent_not_analyzed': [
    'Autovacuum non esegue mai analyze su una tabella partizionata padre: senza ANALYZE sul padre, le query su più partizioni usano stime predefinite.',
  ],
  'sequence.exhaustion_risk': [
    'used_pct è quanta parte del suo intervallo la sequenza ha usato; al 100% nextval fallisce e gli insert si fermano.',
  ],
  'sequence.column_narrower': [
    'Una sequenza più ampia della colonna che riempie fa fallire l’insert quando il suo valore supera il tipo della colonna.',
  ],
  'sequence.value_hidden': [
    'last_value è vuoto per una sequenza che il ruolo di monitoraggio non può leggere, o per una mai usata.',
  ],
  'trigger.user_disabled': [
    'tgenabled D significa disattivato; un trigger di vincolo disattivato smette di far rispettare la sua chiave esterna.',
  ],
  'function.secdef_no_search_path': [
    'Una funzione SECURITY DEFINER senza un proprio search_path usa quello di chi la chiama, che può così mettere oggetti propri al posto di quelli attesi.',
  ],
  'function.untracked': [
    'Con track_functions a none, pg_stat_user_functions resta vuota e le funzioni lente non si trovano.',
  ],
  'extension.upgrade_available': [
    'installed_version più vecchia di default_version: i pacchetti sono stati aggiornati ma in questo database non è stato eseguito ALTER EXTENSION … UPDATE.',
  ],
  'postgis.srid_mixed': [
    'srid 0 è un sistema di riferimento sconosciuto; srid diversi nella stessa tabella rendono i confronti spaziali sbagliati o li fanno fallire.',
  ],
  'postgis.spatial_unindexed': [
    'Una colonna geometry o geography senza un indice GiST, SP-GiST o BRIN che inizi con lei obbliga ogni filtro spaziale a scandire tutta la tabella.',
  ],
  'bloat.estimate_blind': [
    'Connettiti con il ruolo di monitoraggio usato dall’agent: la stima legge pg_stats, che nasconde a un ruolo le statistiche delle colonne che non può leggere.',
    'Una tabella è elencata quando il ruolo non ha SELECT su una sua colonna (unreadable_columns) o quando la row security gli nasconde delle righe (row_security).',
  ],
  config: [
    'Le impostazioni in vigore, con la loro origine (file di configurazione, ALTER SYSTEM, valore predefinito) e l’eventuale riavvio in attesa.',
    'Le evidenze della segnalazione contengono il valore confrontato dall’advisor e la sua soglia.',
  ],
  'config.drift': [
    'Esegui la query su ogni istanza del cluster: i valori sono diversi, quindi un failover cambia il comportamento del database.',
  ],
  'conn.saturation': [
    'Confronta le connessioni in uso con max_connections meno quelle riservate; al limite le nuove connessioni falliscono.',
    'Molte connessioni inattive indicano un pool troppo grande o non condiviso.',
  ],
  'conn.idle_share_high': [
    'Le connessioni inattive occupano memoria e posti; raggruppale per applicazione e client per trovare chi le apre.',
  ],
  'txn.idle_in_transaction': [
    'Una sessione idle in transaction trattiene i suoi lock e il suo snapshot: le righe morte non si possono rimuovere e altre sessioni possono restare in attesa.',
    'L’applicazione in application_name ha lasciato aperta la transazione; idle_in_transaction_session_timeout chiude queste sessioni.',
  ],
  'txn.long_running': [
    'Una transazione lunga trattiene il suo snapshot: vacuum non può rimuovere le righe cancellate dopo il suo inizio.',
  ],
  'txn.prepared_orphan': [
    'Una transazione preparata che nessuno conferma o annulla trattiene i suoi lock e il suo snapshot a tempo indeterminato.',
    'Deve decidere solo il transaction manager che l’ha preparata: COMMIT PREPARED o ROLLBACK PREPARED con il suo gid.',
  ],
  'txn.multixact_wraparound_risk': [
    'multixact_age di ogni database è la distanza dall’ultimo congelamento; le tabelle qui sotto hanno i multixact ID più vecchi e richiedono per prime un vacuum di congelamento.',
  ],
  'txn.wraparound_risk': [
    'xid_age di ogni database è la distanza dall’ultimo congelamento; vacuum non può congelare oltre lo snapshot, la transazione preparata o lo slot di replica più vecchio qui sotto.',
  ],
  'txn.high_rollback_ratio': [
    'rollback_pct è la quota di transazioni annullate; la alzano errori dell’applicazione, tentativi ripetuti o driver che eseguono il rollback per impostazione predefinita.',
  ],
  'lock.long_wait': [
    'blocked_by elenca le sessioni che tengono il lock; la prima della catena è quella da guardare.',
    'Lock e attività › Incidenti catturati conserva le sessioni com’erano quando l’agent ha visto l’attesa.',
  ],
  'vacuum.disabled': [
    'autovacuum e track_counts devono essere entrambi attivi; le tabelle con autovacuum_enabled=false sono escluse una per una.',
  ],
  'vacuum.starvation': [
    'Tutti i worker di autovacuum occupati a lungo significa che le tabelle aspettano il loro turno; quelle con più righe morte sono quelle in attesa.',
  ],
  'archive.disabled': [
    'archive_mode off: nessun archivio del WAL, quindi nessun point-in-time recovery.',
  ],
  'archive.failing': [
    'failed_count in aumento e last_failed_wal mostrano che l’archiviazione fallisce; l’errore di archive_command è nel log del server.',
    'I file WAL in attesa restano in pg_wal finché l’archiviazione non riesce.',
  ],
  'backup.no_basebackup_seen': [
    'L’agent vede un base backup solo mentre viene trasmesso (pg_basebackup) o mentre un backup è in corso; uno strumento che copia i file altrove qui non si vede.',
    'Controlla nel log del tuo strumento di backup l’ultimo backup riuscito.',
  ],
  'wal.directory_large': [
    'pg_wal cresce quando il WAL non si può rimuovere: uno slot di replica non consumato, archiviazione che fallisce, oppure wal_keep_size e max_wal_size impostati alti.',
  ],
  'standby.recovery_conflicts': [
    'Eseguila sullo standby: ogni colonna conta le query annullate perché il replay aveva bisogno di ciò che stavano leggendo.',
    'hot_standby_feedback attivo, o un max_standby_streaming_delay più alto, riducono gli annullamenti in cambio di bloat sul primario o di ritardo di replay.',
  ],
  'standby.replay_paused': [
    'Eseguila sullo standby: replay_paused true significa che il WAL arriva ma non viene applicato, quindi lo standby resta indietro.',
    'Qualcuno ha eseguito pg_wal_replay_pause() o è stato raggiunto un recovery target; pg_wal_replay_resume() lo fa ripartire (qui non viene eseguita: cambia lo stato).',
  ],
  'subscription.disabled': [
    'Eseguila sul subscriber, nel database della sottoscrizione: una sottoscrizione disattivata o senza pid del worker significa che non viene applicato nulla.',
    'I contatori degli errori aumentano a ogni apply o sincronizzazione di tabella fallita; l’errore è nel log del server.',
  ],
  'logical_slot.spill_high': [
    'spill_bytes sono i dati decodificati scritti su disco perché una transazione non entrava in logical_decoding_work_mem.',
  ],
  'security.monitoring_role_can_write': [
    'Connettiti con il ruolo di monitoraggio usato dall’agent: deve poter leggere le statistiche e nient’altro.',
    'rolsuper o permessi di scrittura sulle tabelle significano che una password dell’agent trapelata può cambiare i dati.',
  ],
}
