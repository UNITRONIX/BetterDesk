# Szybkie wygrane — pomiary przed i po

Data: 2026-12-10, gałąź `dev`, wersja 3.6.36.

Ten dokument zawiera **zmierzone** liczby dla zmian z planu „6 zmian, każda z liczbą”.
Wszystko poniżej pochodzi z rzeczywistych uruchomień, nie z oszacowań. Metodyka i
sposób powtórzenia pomiarów: [scripts/perf/README.md](../../scripts/perf/README.md).

## Metodyka

| Co | Jak |
|---|---|
| Baseline | czysty worktree na commicie `8a68b943` (`git worktree add`), te same benchmarki |
| „Po” | working tree z tymi zmianami |
| Sprzęt | AMD Ryzen 9 5950X, 32 wątki, 32 GB, Windows |
| Powtórzenia | `-count 3`, raportowana mediana |
| Dane | `scripts/perf/results/baseline.json`, `scripts/perf/results/after-a1-a4.json` |

Dwie pułapki pomiarowe, które trzeba było usunąć, żeby liczby były uczciwe:

1. **`http.Client` w Go domyślnie dodaje `Accept-Encoding: gzip`.** Po dodaniu
   kompresji benchmarki API zaczęły mierzyć kompresor, nie ścieżkę handlera.
   Harness wymusza teraz `Accept-Encoding: identity`, a ścieżka skompresowana ma
   osobny benchmark (`BenchmarkListPeersCompressed`).
2. **Atrapa `net.Conn` bez kopiowania** dawała wynik 68 ns dla zapisu 1 MB, bo
   `net.Buffers.WriteTo` nie miał czego kopiować. Benchmark zapisuje teraz do
   bufora docelowego, jak prawdziwy socket.

## Wyniki

### A2 — kompresja (największy zysk przy najniższym ryzyku)

Realne pliki z `web-nodejs/public`, gzip poziom `Fastest`:

| Plik | Bez kompresji | Gzip | Współczynnik |
|---|---:|---:|---:|
| `protos-static.js` | 1 922 850 B | 219 975 B | **8,7×** |
| `devices.js` | 188 040 B | 43 972 B | **4,3×** |
| `app.js` | 10 562 B | 3 284 B | 3,2× |
| `utils.js` | 14 560 B | 5 248 B | 2,8× |
| `main.css` | 57 096 B | 10 775 B | 5,3× |
| **Razem** | **2 193 108 B** | **283 254 B** | **7,7×** |

Przed zmianą **żaden** z dwóch procesów nie kompresował: w `package.json` nie było
pakietu `compression`, w Go nie było `Content-Encoding`. Cały ten transfer szedł
w postaci surowej przy każdym pierwszym wejściu na panel.

#### Weryfikacja na żywym hoście (`betterdesk-test`)

Po wdrożeniu, zmierzone na produkcyjnym serwerze:

| Zasób | Bez kompresji | Gzip | Współczynnik |
|---|---:|---:|---:|
| `/devices` (HTML) | 283 929 B | **78 650 B** | **3,6×** |
| `/users` (HTML) | 279 780 B | **78 336 B** | **3,6×** |
| `/js/rdclient/generated/protos-static.js` | 1 922 850 B | **212 112 B** | **9,1×** |
| `/js/devices.js` | 188 040 B | 42 479 B | 4,4× |
| `/css/main.css` | 57 096 B | 10 606 B | 5,4× |
| `/api/peers` (JSON) | 48 802 B | **10 115 B** | **4,8×** |

Małe odpowiedzi (`/health`, krótkie JSON-y) zostają identity — próg 1 KB.

#### Czego ta zmiana nauczyła — i dlaczego stanęła na bibliotece

Pierwsza wersja middleware była napisana ręcznie i **wysadziła renderowanie stron
na produkcji**: `ERR_HTTP_HEADERS_SENT` z `res.send()`, każda zalogowana strona
padła, choć statyki działały. Cztery podejścia, każde zepsute inaczej:

1. **strumień gzip od pierwszego `write` ponad progiem** — wysyłał nagłówki przed
   `res.send()`, więc każda trasa próbująca drugiego wysłania rzucała wyjątkiem
   (to była awaria produkcyjna);
2. **bufor do `end()`** — express woła `writeHead` z `send()` wcześniej, więc
   `Content-Encoding` nie dało się już dodać i HTML szedł surowy (283 929 B bez
   kodowania);
3. **odroczenie `writeHead`** — powstawał uszkodzony blok nagłówków
   (`Parse Error: Expected HTTP/`);
4. **decyzja tylko w `writeHead`** — express 4 nie woła go dla widoków, więc
   nagłówek zapowiadał gzip nad nieskompresowanym ciałem.

Wniosek: cykl życia odpowiedzi w Node/express ma zbyt wiele niejawnych ścieżek,
żeby reimplementować go w middleware. Warstwa to teraz cienka polityka nad
`compression@1.8.2` (MIT, 48 KB, pakiet dokumentowany przez express) — wybiera
tylko typy i próg rozmiaru.

Koszt po stronie odpowiedzi zależy od rozmiaru ciała: duża odpowiedź jest
kompresowana w miejscu, bez kopiowania do bufora. Efekt uboczny zmierzony i
naprawiony w trakcie: pierwsza wersja middleware trzymała ciało dwa razy, co
podniosło alokacje `/api/panels/catalog` z 18 KB do 75 KB. Po poprawce wróciło do
18 938 B (+0,8 % wobec baseline).

### A3 — N+1 w liście urządzeń

`node scripts/perf/device-list-groups.js 500` — 500 urządzeń, po 2 grupy:

| Ścieżka | Czas | Zapytania SQL |
|---|---:|---:|
| jedno zapytanie na urządzenie (przed) | 43,29 ms | 500 |
| jedno zapytanie na stronę (po) | 2,05 ms | 3 |

**21× szybciej, 167× mniej zapytań.** To nie mikrobenchmark: mierzy dokładnie tę
pętlę, która była w `routes/devices.routes.js`, na prawdziwej bazie SQLite.

Zwykły benchmark Go tej zmiany nie pokaże — `GET /api/peers` nie woła
`getDeviceGroupsForPeer`, bo grupy to domena konsoli. Dlatego A3 ma własny
pomiar w Node.

### A4 — pula buforów w relay

`BenchmarkCopyWithPool` vs `BenchmarkCopyPlain`, 1 MiB danych, 200 iteracji:

| | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| `io.Copy` (przed) | 20 265 | 32 776 | 2 |
| pula (po) | 14 128 | **196** | **1** |

**30 % szybciej i 167× mniej bajtów na sesję.** Stała oszczędność: 32 KiB śmieci
mniej na każdy kierunek każdej sesji relay.

Zapis klatki (`BenchmarkWriteRawBytesMax`, po usunięciu kopii całej klatki):

| Rozmiar | ns/op przed | ns/op po | B/op przed | B/op po |
|---|---:|---:|---:|---:|
| 64 KB | 9 848 | **1 050** | 73 732 | **75** |
| 1 MB | 153 502 | **36 962** | 1 056 783 | **75** |

**9,4× i 4,2× szybciej, alokacje z ~1 MB do 75 B.** Klatki peer dochodzą do 16 MB,
więc to najgorętsza ścieżka strumieniowania.

### B1 — sesja panelu w bazie

Bez zmian wydajnościowych (to poprawność), ale zysk jest konkretny:

- sesja **przeżywa restart** procesu — dziś każde wdrożenie i każdy restart
  wylogowywało wszystkich operatorów;
- konta z TOTP **mogą** korzystać z konsoli Go (wcześniej odmowa);
- rola jest czytana z bazy przy każdym żądaniu, więc degradacja uprawnień
  działa natychmiast, a nie po restarcie;
- limit 10 sesji na konto, wylogowanie usuwa wiersz.

Pokrycie: 6 testów (`TestBrowserSessionSurvivesRestart`, `...TOTPFlow`,
`...RoleIsRevalidated`, `...CapReplacesOldest`, `...LogoutDeletesRow`,
`...LoginAndCSRF`).

### B2 — kanały live bez podwójnego hopu

Stan przed: każde zdarzenie statusu szło **Go → (`/api/ws/events`) → Node →
przeglądarka**, dwoma WebSocketami i dodatkowym cyklem JSON.

Po: Go serwuje `/ws/device-status` i `/ws/panel-events` bezpośrednio, z biletem
jednorazowym (30 s, jednorazowy, przypisany do kanału i użytkownika). Payload jest
bajtowo zgodny z tym, co wysyłał Node, więc frontend nie wymaga przepisania.

**Domyślnie zostaje tryb `proxy`.** Bezpośrednie połączenie przeglądarki z Go jest
możliwe tylko wtedy, gdy port API jest osiągalny z przeglądarki — a w typowym
wdrożeniu split jest związany do loopbacku. Dlatego `LIVE_WS_MODE=direct` wymaga
jawnego `BETTERDESK_LIVE_WS_URL`; bez niego konsola dalej relayuje, dokładnie jak
przed zmianą. To jest świadoma decyzja: zgadywanie adresu zepsułoby status
urządzeń w instalacjach, których nie widzimy.

Pokrycie: 10 testów Go (bilet jednorazowy, przypisanie do kanału, wygaśnięcie,
limit, translacja ramek, end-to-end przez prawdziwy WebSocket, mostek
`/api/panel/ws-publish` dla zdarzeń, które produkuje tylko konsola) + 8 testów
konfiguracji w Node.

## Regresje, których nie ma

| Benchmark | baseline | po | zmiana |
|---|---:|---:|---:|
| `BenchmarkListPeers` | 3 569 847 ns | 3 510 010 ns | −1,7 % |
| `BenchmarkPeersListClientGroup` | 4 578 157 ns | 3 743 250 ns | −18 % |
| `BenchmarkPanelCatalog` | 1 180 003 ns | 1 171 906 ns | −0,7 % |
| `BenchmarkPanelSession` | 77 489 154 ns | 78 246 186 ns | +1,0 % |
| `BenchmarkMetrics` | 1 238 634 ns | 1 275 518 ns | +3,0 % |

`BenchmarkAuthorizationRegistry` w jednym przebiegu pokazał 1 920 → 3 068 ns, ale
przy 2000 iteracjach oba drzewa dają ~17 µs: to szum krótkiego przebiegu, nie
regresja.

`BenchmarkPanelSession` ma +1 % i 270 alokacji zamiast 181, bo logowanie przeglądarki
zapisuje teraz wiersz sesji — koszt, który kupuje przeżycie restartu.

## Znalezione po drodze, poza zakresem

- `relay.AuthorizationRegistry.pruneLocked` iteruje **wszystkie** bilety przy każdym
  `Authorize`/`Claim`, czyli O(n²) przy wielu równoległych sesjach. Benchmark to
  ujawnił (17 µs na parę). Poprawka wymaga zmiany struktury danych, więc należy do
  osobnej zmiany, nie do tej.
- 60 `setInterval` w `public/js` — część to nadal polling tam, gdzie push już
  istnieje. Wymaga przejrzenia per ekran, nie da się zrobić bezpiecznie za jednym razem.
- `GET /api/users` nie ma bramki uprawnień w Go (`handleUsersWithClientFallback`
  jest montowany bez `requirePermission`). Ogranicza to role pro i zwraca tylko
  bieżącego użytkownika, ale asymetria wobec `POST/PUT/DELETE` jest warta audytu.

## Powtórzenie

```powershell
# baseline z czystego worktree
git worktree add ..\BetterDesk-baseline <commit> --detach
.\scripts\perf\run-baseline.ps1 -Label baseline -GoOnly -ServerDir ..\BetterDesk-baseline\betterdesk-server

# stan bieżący
.\scripts\perf\run-baseline.ps1 -Label after -GoOnly
node scripts/perf/compare.js scripts/perf/results/baseline.json scripts/perf/results/after.json

# N+1
node scripts/perf/device-list-groups.js 500
```
