# BetterDesk Next 4.0 — Prompt: Pełnoprawny Helpdesk

> **Uwaga realizacyjna:** Jest to projekt iteracyjny — jeden prompt nie zrealizuje całej funkcjonalności. Pracuj etapami (architektura i model danych → backend i porty → grupy firmowe i rejestracja klienta → panel klienta i firmy → panel pomocników/adminów → integracja z klientem desktopowym → powiadomienia i automatyczne łączenie), dbając o stabilność, testy i możliwość wdrażania w produkcji.

---

## 1. Cel główny

Zaprojektuj i wdróż **pełnoprawny system Helpdesk** jako kluczowy moduł **BetterDesk Next 4.0**, ściśle zintegrowany z istniejącym ekosystemem zdalnego wsparcia BetterDesk (panel webowy + klient desktopowy).

---

## 2. Kluczowe funkcje systemu

- **Przeglądanie i analiza zgłoszeń** przez użytkowników (klientów) oraz administratorów / pomocników.
- **Zarządzanie statusami zgłoszeń** w całym cyklu życia ticketa.
- **Automatyczne powiadomienia** o zmianach i wykonaniu / zakończeniu zgłoszenia.
- **Automatyczne łączenie do komputerów klientów** bezpośrednio z poziomu obsługiwanego zgłoszenia (integracja z sesją zdalną BetterDesk).

---

## 3. Zgłoszenie (Ticket) od strony klienta

Klient inicjuje zgłoszenie przez **publiczny panel webowy** albo **przycisk „zgłoś pomoc”** w kliencie BetterDesk (zewnętrzne przesuwalne okienko; szczegóły w sekcji 12.1):

1. **Opis problemu** — wpisany własnymi słowami przez użytkownika.
2. **Zrzut ekranu**:
   - automatyczny zrzut ekranu w momencie zgłoszenia, **lub**
   - możliwość zaznaczenia wybranego fragmentu ekranu z błędem.
3. **Preferowany czas pomocy** — określenie dogodnego okna czasowego na kontakt / sesję zdalną.
4. **Opcjonalne załączniki**, w tym:
   - standardowe pliki dodane przez użytkownika,
   - **inteligentne pobranie logów Windows** (w okienku klienta domyślnie włączone, z możliwością wyłączenia) wyłącznie z ostatnich **2–3 godzin** (bez pobierania całej historii zdarzeń, aby paczka była lekka i konkretna diagnostycznie).

---

## 4. Panel pomocników (Agentów / Administratorów)

Panel obsługi zgłoszeń powinien zapewniać kompletny warsztat pracy:

- **Priorytet zgłoszenia** — ustalany przy tworzeniu lub modyfikowany przez administratora.
- **Podgląd zgłoszenia** — pełny opis, zrzuty ekranu, załączniki, zebrane logi Windows oraz dane urządzenia.
- **Potwierdzanie błędu** — formalne oznaczenie / weryfikacja zgłoszonego problemu.
- **Wymuszony workflow** — wymóg **rozpoczęcia zadania** (przejęcia / startu pracy nad ticketem) przed udzieleniem pomocy / uruchomieniem sesji zdalnej. Rozpoczęcie uruchamia licznik czasu i odblokowuje połączenie nadzorowane albo nienadzorowane, a historia połączeń z powodami zostaje w tickecie (sekcja 12.4).
- **Statusy zgłoszeń** — co najmniej: nowe, **w toku**, **zakończone** (z historią zmian).
- **Czat z klientem** — dwustronna komunikacja tekstowa w kontekście konkretnego ticketa, między osobą, która rozpoczęła ticket, a zgłaszającym (role, przypisywanie i zasady: sekcja 12).
- **Czas trwania ticketa** — automatyczne zliczanie czasu obsługi zgłoszenia (od rozpoczęcia do zakończenia, z możliwością raportowania).
- **Pochodzenie z firmy** — wyraźne przypisanie każdego zgłoszenia i użytkownika do konkretnej firmy (tenant/organizacja).

---

## 5. Architektura, porty i model firmowy (Multi-tenant)

### Porty, domeny, instalatory i certyfikaty TLS
- **Panel administratorów / pomocników**: port **`5443`**, domyślnie certyfikat **self-signed** z możliwością podpięcia **własnego certyfikatu** (custom TLS cert). Działa wyłącznie w sieci lokalnej (patrz „Dwa osobne panele”).
- **Panel klienta**: osobna, publicznie dostępna aplikacja na **dodatkowym, wydzielonym porcie** (separacja od panelu administracyjnego, obsługa per firma).
- **Izolacja domenowa i wsparcie w instalatorach**: przygotuj instalatory (np. `betterdesk.sh`, `betterdesk.ps1` oraz konfigurację reverse proxy / TLS), które pozwalają wyprowadzić porty helpdesku na **oddzielną domenę** (np. `helpdesk.nazwafirmy.pl` zamiast ścieżki `betterdesk.nazwafirmy.pl/helpdesk`) z osobnym portem — jest to najbezpieczniejsze rozwiązanie izolujące ruch kliencki od panelu administracyjnego.

### Dwa osobne panele (bezwzględne rozdzielenie)

**Panel administratorów**
- Działa bezpośrednio w lokalnym panelu BetterDesk. Jest dostępny wyłącznie z sieci lokalnej firmy świadczącej pomoc i **nie jest publikowany na zewnątrz** (brak publicznego reverse proxy, port zamknięty na firewallu).
- Pracują w nim Administratorzy i Userzy (sekcja 6): przetwarzają zgłoszenia, zarządzają firmami i kontami.

**Panel klienta**
- Nowy, **publicznie dostępny**, przeznaczony wyłącznie dla użytkowników zgłaszających konkretnych firm.
- Osobna aplikacja na własnym porcie albo domenie (np. `helpdesk.nazwafirmy.pl`), z własną sesją i własnymi ciasteczkami. Nie współdzieli tras, sesji ani widoków z panelem administratorów.
- Dostęp do danych tylko przez **wąskie API** ograniczone do operacji helpdeskowych: lista własnych zgłoszeń, utworzenie zgłoszenia i czat w ramach własnego zgłoszenia (sekcja 12).
- Zgłoszenia z panelu klienta trafiają do kolejki w panelu administratorów, gdzie przetwarzają je administratorzy i operatorzy pracujący na serwerze BetterDesk.

**Rozdzielenie**
- Konto helpdesk (sekcja 6.5) działa wyłącznie w panelu klienta. Nie loguje się do panelu administratorów i nie ma dostępu do niczego poza helpdeskiem.
- Typ konta jest sprawdzany **po stronie serwera** przy każdym żądaniu, z domyślną odmową. Ukrycie elementów w interfejsie nie jest zabezpieczeniem.
- Publiczna ekspozycja wymaga: TLS, limitów prób logowania i żądań, ochrony CSRF, limitów rozmiaru załączników oraz braku możliwości enumeracji kont i zgłoszeń.

### Model rozliczeniowy („seaty” / miejsca)
- Firmy posiadają wykupioną pulę **miejsc („seatów”)** — przykładowo: **200–300 zł/mies. = 10 miejsc**.
- System egzekwuje limit aktywnych kont / miejsc w ramach danej firmy.

### Konta po stronie firmy i po stronie operatorów
- **Firma sama tworzy i zarządza kontami swoich użytkowników** (są to **konta helpdesk**, sekcja 6.5) w ramach wykupionych miejsc:
  - pola konta: **imię**, **nazwisko**, **e-mail**, **hasło początkowe**,
  - **wymuszona zmiana hasła przy pierwszym logowaniu**.
- Konta może też tworzyć **operator BetterDesk**: osoba z wyższymi uprawnieniami (Administrator albo User z `2` do obszaru kont i firm), która **nie jest kontem helpdesk**. Operator zakłada konto dla konkretnej firmy albo rejestruje użytkownika po swojej stronie, z tymi samymi polami i wymuszoną zmianą hasła.
- Konto założone przez operatora wlicza się do limitu miejsc firmy. Przekroczenie limitu wymaga świadomej decyzji Administratora zapisanej w audycie.
- **Podział odpowiedzialności**: codzienne zarządzanie kontami pracowników pozostaje po stronie firmy. Operator BetterDesk zakłada konta w razie potrzeby (rejestracja, pierwsze konto firmy, pomoc), a poza tym obsługuje zgłoszenia.

---

## 6. Model kont: trzy typy kont (zastępuje obecne 7 ról) i konto helpdesk

Obecny model 7 ról (`super_admin`, `admin`, `global_admin`, `server_admin`, `operator`, `viewer`, `guest_issuer`, `pro`) zostaje zastąpiony **modelem trzech kont**: Administrator, User, Pro. Dodatkowo Next 4.0 wprowadza nowy, czwarty typ: **konto helpdesk** (sekcja 6.5). Nie powstaje ono z migracji. W przyszłości planowane jest także konto **administratora firmy** (sekcja 6.6).

### 6.1 Administrator
- Pełne, **niezmienialne** uprawnienia do wszystkiego w panelu (wszystkie sekcje, konfiguracja serwera, użytkownicy, firmy, Helpdesk).
- Po nadaniu roli Administrator dostęp do Helpdesku jest **automatyczny** — bez dodatkowych ustawień Administrator może od razu pracować w Helpdesku.
- „Wszystko” dotyczy panelu i danych. **Materiał kluczy prywatnych serwera jest poza zasięgiem API dla każdej roli**, także Administratora (sekcja 11).

### 6.2 User
- Uprawnienia nadawane **ręcznie, per obszar**, w skali trzystopniowej:
  - `0` — brak dostępu,
  - `1` — tylko podgląd (`read`),
  - `2` — podgląd i zapis (`read` + `write`).
- User musi mieć **jawnie** nadane uprawnienia do Helpdesku:
  - `read` — wyświetla wszystko, co dzieje się w Helpdesku (zgłoszenia, statusy, czat, logi), **bez możliwości interakcji**,
  - `write` — pozwala **wchodzić w interakcję** ze zgłoszeniami (zmiana statusu, rozpoczęcie zadania, czat w zgłoszeniu, do którego jest przypisany (sekcja 12), uruchomienie sesji zdalnej).
- Ograniczenia uprawnień muszą być **bezwzględnie respektowane** zarówno w interfejsie, jak i po stronie backendu/API — brak uprawnienia oznacza brak dostępu także przy bezpośrednim wywołaniu adresu URL lub endpointu.

### 6.3 Konto Pro (API)
- Trzecie, **oddzielne** konto — całkowicie odcięte od panelu webowego.
- Serwer BetterDesk jest **kompatybilny wstecznie z klientami RustDesk**. **BetterDesk Client** to ulepszona wersja klienta RustDesk przygotowana stricte pod ten serwer.
- Konto Pro służy do logowania się do klientów **BetterDesk Client i RustDesk** oraz korzystania z funkcji Pro — musi być **kompatybilne z oboma**.
- **Brak dostępu** do listy urządzeń oraz do książki adresowej klientów.

### 6.4 Mapowanie wsteczne kompatybilności (aktualizacja do Next 4.0)

Migracja ról do trzech kont (Administrator, User, Pro) odbywa się **automatycznie w tle** podczas aktualizacji do Next 4.0 — także na **gałęzi testowej `dev`**. Bez udziału użytkownika i bez potwierdzenia operatora.

Migracja musi być **bardzo delikatna**: **hasła i pozostałe dane kont nie mogą się zmieniać** (login, hash hasła, e-mail, przynależności inne niż mapowana rola). Zmieniany jest wyłącznie model konta i wynikające z niego uprawnienia.

**Modal poaktualizacyjny:** po zakończeniu migracji, gdy zaloguje się użytkownik z uprawnieniami Administratora albo zarządzania użytkownikami, pojawia się modal informujący o aktualizacji BetterDesk Next i o tym, że nowy sposób analizowania kont został wdrożony. Modal pokazuje, jak konta **zostały** zmigrowane i na jakie uprawnienia. Podkreśla, że nowe uprawnienia dają większą elastyczność, a poprzednie skale użytkowników zostały skompresowane do trzech typów. Modal nie blokuje migracji — informuje o już wykonanej zmianie.

User po migracji dostaje w **edycji konta** zestaw przełączników uprawnień (`0` / `1` / `2` per obszar), żeby dało się go elastycznie konfigurować.

Mapowanie:

| Obecna rola | Nowe konto | Uwagi |
|---|---|---|
| `super_admin`, `admin`, `global_admin` | Administrator | — |
| `server_admin` | Administrator | — |
| `operator` (operator zdalny) | User | Wymaga ręcznego nadania uprawnień |
| `viewer` (obserwator) | User | Uprawnienia wyłącznie `read`, bez zapisu |
| `pro` (konto API Pro) | Konto Pro | — |
| `guest_issuer` | User | Z uprawnieniami do nadawania dostępów gościnnych |

### 6.5 Konto helpdesk (zgłaszający)
- Nowy, czwarty typ konta, **niepowstający z migracji** (żadna dotychczasowa rola na nie nie mapuje). Zakłada je firma albo operator BetterDesk (sekcja 5).
- Dostęp **wyłącznie** do helpdesku i strony użytkownika w panelu klienta:
  - podgląd **własnych** zgłoszeń,
  - tworzenie nowych zgłoszeń,
  - dwustronny czat w ramach własnych zgłoszeń (sekcja 12).
- Brak dostępu do czegokolwiek poza helpdeskiem: panel administratorów, urządzenia, książka adresowa, użytkownicy, ustawienia, pliki, klucze, zgłoszenia innych osób i innych firm. Rozdzielenie jest **bezwzględne** i egzekwowane po stronie serwera.
- Zgłoszenia z panelu klienta trafiają do przetwarzania przez administratorów i operatorów w panelu administratorów.
- Każde konto należy do jednej firmy i wlicza się do jej miejsc.
- Wszystko, co wykracza poza powyższy zakres, wymaga osobnej decyzji.

### 6.6 Przyszłe konto „administrator firmy” (strona zarządcza firmy)
- **Planowany** typ konta, poza obecnymi trzema kontami (Administrator, User, Pro) i kontem helpdesk. Nie powstaje z migracji ról; trafia do planu jako etap przyszły (etap 15) i **nie blokuje** obecnych etapów.
- **Zakładanie i lista:** w **zakładce firmy** (panel administratorów, sekcja 9) tworzy się **listę kont** z dostępem do **wszystkich zgłoszeń danej firmy** w trybie **tylko do odczytu**. Lista pokazuje, kto z firmy ma takie konto i **kto ma dostęp do raportów**, więc firma helpdeskowa może wskazać zarządcy właściwą osobę.
- Osoba z takim kontem (np. pracownik Y firmy X) może:
  - **przeglądać wszystkie zgłoszenia wszystkich pracowników firmy X** wraz ze statusami (tylko odczyt, bez zmian statusu, bez pisania w cudzych czatach),
  - **tworzyć własne nowe zgłoszenia** — przez publiczny panel webowy i przez klienta BetterDesk (jak konto helpdesk, sekcja 6.5; w swoich zgłoszeniach ma pełny czat),
  - **odczytywać raporty pracy** (sekcja 13) dotyczące zgłoszeń swojej firmy: wyłącznie raporty **zatwierdzone** przez człowieka (szkice AI są niewidoczne), wraz z czasem obsługi ticketów, tak aby można było zsumować godziny w miesiącu.
- **Cel:** strona zarządcza firmy X analizuje, co się działo, i odpowiada na pytania firmy helpdeskowej o **uzasadnienie godzin** (np. 300 godzin w miesiącu) — na podstawie ticketów, czasu obsługi, raportów i **rejestru połączeń** z powodami użycia dostępu nienadzorowanego (sekcja 12.4).
- Widzi historię połączeń w ticketach swojej firmy (tryb, osoba, czas, powód przy nienadzorowanym), w trybie tylko do odczytu. Wpisy rejestru są niezmienne, więc firma widzi to samo, co zapisano w momencie połączenia.
- Granice (obowiązują od pierwszego dnia): wyłącznie jedna własna firma, brak dostępu do zgłoszeń innych firm, brak dostępu do panelu administratorów, urządzeń, kluczy i ustawień serwera. Rozdzielenie jest egzekwowane po stronie serwera tak samo jak dla konta helpdesk (ochrona przed IDOR między firmami).
- Pytania do rozstrzygnięcia przy realizacji: czy konto wlicza się do miejsc firmy, czy raport szczegółowy (komendy i logi terminala) ma być widoczny dla firmy, czy tylko zwięzły (domyślnie zwięzły), czy firma sama też może zakładać takie konta.

---

## 7. Referencja funkcjonalna i spójność z UX 3.5

- **URL referencyjny (wyłącznie poglądowy):** `https://store.codervent.com/ticketly-tanstack/customers/companies`

**Ważne zastrzeżenie projektowe:**
- Powyższy link stanowi **wyłącznie materiał poglądowy** — referencję do **zakresu funkcji** kompletnego helpdesku, a **NIE wzór do kopiowania interfejsu**.
- Wszystkie istotne funkcje widoczne na stronie referencyjnej (m.in. zarządzanie firmami, przypisani klienci, lista i szczegóły zgłoszeń, filtry, statusy, priorytety, nawigacja operacyjna) mają zostać uwzględnione jako wymagania funkcjonalne.
- **Interfejs Helpdesku musi zachować obecny UX 3.5 BetterDeska** — ten sam styl wizualny, komponenty, układ i spójność z resztą konsoli.

---

## 8. Przypisywanie urządzeń i kierunek szybkiego helpdesku

- Migracja musi umożliwić przypisywanie urządzeń **nie tylko do grup**.
- **Odtworzenie firm jako przypisanie do grupy** — istniejące firmy (organizacje) mają dać się odwzorować jako przypisanie urządzeń i użytkowników do grupy.
- Kierunek produktu: przeróbka BetterDeska tak, by spełniał rolę **szybkiego helpdesku**.
- **Na ten moment skupiamy się na użytkownikach** (model trzech kont, delikatna migracja ról, przełączniki uprawnień). Przypisanie urządzeń i firm jako grup jest częścią planu, ale nie pierwszym etapem implementacji.

---

## 9. Grupy firmowe i automatyczna rejestracja klienta

### 9.1 Grupy ręczne i firmowe
- Obok **grup ręcznych** (tworzonych przez administratora dowolnie) wprowadzamy **grupy firmowe**.
- Do grupy firmowej przypisuje się **urządzenia**. Firma odpowiada grupie firmowej (odwzorowanie opisane w sekcji 8).
- Każda firma dostaje **unikalny link pobrania klienta BetterDesk**, powiązany wyłącznie z jej grupą.

### 9.2 Instalator i automatyczna rejestracja
- Klient jest dostarczany **instalatorem z sekcji 10** (ta sama binarka serwera dla wszystkich firm). Link firmy nie buduje osobnej binarki.
- Na stronie pobrania firmy, po instalacji, pojawia się **przycisk**, który użytkownik klika.
- Kliknięcie wysyła do klienta informację, do jakiej firmy urządzenie należy (na podstawie tokenu z unikalnego linku).
- Klient komunikuje się z serwerem i **automatycznie rejestruje się** w odpowiedniej grupie firmowej.
- Cel: wyeliminowanie ręcznego przypisywania każdego klienta do firmy, które przy dużej liczbie urządzeń staje się nie do utrzymania.

### 9.3 Zasady bezpieczeństwa (wymagane)
- **Przypisanie do firmy wyznacza wyłącznie serwer** na podstawie tokenu z linku firmowego. Klient nie może wskazać w żądaniu dowolnej firmy ani grupy.
- Token firmowy jest **losowy i nieprzewidywalny**, przechowywany w postaci zahashowanej, a administrator może go **unieważnić lub rotować**. Po rotacji stary link przestaje rejestrować urządzenia.
- Rejestracja podlega **limitowi miejsc** firmy. Urządzenia ponad limit nie są rejestrowane automatycznie — trafiają do **zatwierdzenia przez administratora** (istniejący mechanizm rejestracji / `enrollment.approve`).
- Rejestracja urządzenia do grupy firmowej **nie nadaje** mu żadnych uprawnień w panelu ani dostępu do kont użytkowników.
- Endpoint rejestracji: limit prób (rate limit), walidacja danych wejściowych, odpowiedź bez ujawniania innych firm i grup, zdarzenia zapisywane w audycie.
- Pobrany pakiet klienta z unikalnego linku **nie może zawierać sekretów ani danych innych firm**.
- Zmiany w aktualizacji i w `.env` nie mogą nadpisywać sekretów; przypisania urządzeń i grup muszą przetrwać migrację bez utraty danych.

---

## 10. Budowa klientów i model bezpieczeństwa

Model **hybrydowy** zastępuje lokalną kompilację całych klientów na serwerze. GitHub buduje binarki, serwer dokłada tylko własną konfigurację łączności.

### 10.1 Binarki bazowe z GitHuba
- GitHub buduje bazowe binarki **Linux, Windows i macOS** **raz na aktualizację** klientów.
- Binarka bazowa **nie zawiera konfiguracji serwera ani kluczy serwera**.
- Do następnej aktualizacji serwer używa pobranych binarek bez ponownej kompilacji.
- Ta sama binarka bazowa służy wszystkim firmom jednego serwera. Przypisanie do firmy zostaje przy linku i przycisku z sekcji 9.

### 10.2 Konfiguracja łączności na serwerze
- Po pobraniu binarek serwer BetterDesk generuje **unikalny plik konfiguracyjny** (logicznie `config.txt`) z danymi automatycznej łączności **tego serwera**.
- Konfiguracja jest per serwer, nie per firma i nie per GitHub. Klucz serwera wygenerowany przy konfiguracji BetterDeska **przetrwa aktualizacje** produktu.
- `config.txt` jest tylko postacią danych przed spakowaniem. Po instalacji **nie zostaje jako jawny plik** na dysku.

### 10.3 Instalatory
- Instalator pakuje **binarkę + konfigurację**:
  - Windows: **MSI**,
  - Linux: **osobny pakiet na dystrybucję**,
  - macOS: format właściwy dla systemu.
- Instalator prowadzi użytkownika za rękę, w stylu TeamViewer.
- Przycisk na stronie pobrania firmy **musi jasno mówić**, że służy do rejestracji klienta w danej firmie w ustawieniach helpdesku i że kliknięcie jest niezbędne, aby dopasować osobę do firmy (sekcja 9).
- Link firmy jest unieważnialny (sekcja 9.3). Pakiet nie zawiera danych innych firm ani klucza prywatnego serwera.

### 10.4 Odczyt konfiguracji i para kluczy
- Bezwzględne zadanie instalatora: **zaszyfrować i ukryć** konfigurację w magazynie systemu.
  - Windows: rejestr + **DPAPI** (klucz maszyny albo użytkownika),
  - Linux i macOS: systemowy **keyring**.
- Przy starcie klient **odczytuje konfigurację z chronionego magazynu**, odszyfrowuje ją i łączy się z serwerem. Nie czyta jawnego pliku.
- Ochrona sesji opiera się na parze kluczy: **klucz publiczny klienta** i **klucz publiczny serwera**. Klucz prywatny serwera zostaje na serwerze i nie wchodzi do binarki, instalatora ani konfiguracji.
- Klient odszyfrowuje własną konfigurację **magazynem maszyny** (DPAPI / keyring), nie kluczem prywatnym serwera. Inaczej musiałby ten klucz mieć u siebie.
- Kopia konfiguracji wyniesiona z maszyny, bez jej DPAPI albo keyringu, jest bezużyteczna. Sama konfiguracja nie wystarcza też do sesji: bez klucza prywatnego serwera nie da się przejść walidacji tego serwera.
- Jeśli binarka albo konfiguracja **nie zostanie zwalidowana kluczem serwera**, sesja **nie może zostać ponownie połączona**.

### 10.5 Identyfikacja użytkownika
- Po uruchomieniu klienta użytkownik wpisuje **imię i nazwisko**, aby przy zgłoszeniu helpdesku został przypisany do konkretnej osoby.
- Mechanizm **autonomicznego przypisania** w formacie „imię nazwisko — nazwa firmy”. Użytkownicy wykonują tę część samodzielnie.
- Administrator może **przypisać lub poprawić** osobę ręcznie w panelu.
- Dane wpisane przez klienta są **niezweryfikowane**: walidacja długości i znaków, escapowanie w panelu, brak wpływu na uprawnienia (uprawnienia User nadaje wyłącznie administrator, sekcja 6).
- Klient **nie może przepiąć się** na istniejącego użytkownika przez wpisanie jego nazwiska.

### 10.6 Rotacja, ban i aktualizacja
- Po wycieku pracownicy helpdesku **banują** takiego klienta i wysyłają **odświeżenie tokenu** do wszystkich klientów zbudowanych (spakowanych) dla tego serwera.
- Każdy klient incoming-only ma **aktualizację z serwera, na którym powstał jego pakiet**. Nie bierze jej z innego serwera.
- Zwykła aktualizacja BetterDeska **nie rotuje** klucza serwera. Rotacja jest osobną, świadomą akcją po wycieku, razem z banem i odświeżeniem tokenów.
- Ban, rotacja i odświeżenie tokenu są w audycie. Aktualizacja nie nadpisuje przypisań firm, klucza serwera ani konfiguracji w magazynie systemu.

---

## 11. Bezpieczeństwo API BetterDesk — audyt

### 11.1 Wymagania
- Klucz prywatny serwera (Ed25519, `id_ed25519`) i pozostałe sekrety (klucze VAPID, klucz telemetrii, `.env`) są chronione **wyłącznie po stronie serwera**. Nie trafiają do klienta, do odpowiedzi API ani do logów.
- API odpowiada tylko na uwierzytelnione żądania, poza jawnie wymienionymi ścieżkami publicznymi.
- Wyniki audytu tworzą **priorytetowy** etap planu (etap 13), obowiązkowy **przed wdrożeniem produkcji**.

### 11.2 Stan obecny (przegląd statyczny)
Zgodne z wymaganiami:
- Serwer Go (`betterdesk-server`): middleware działa w trybie default-deny. Lista ścieżek publicznych jest jawna, z uzasadnieniem dla każdej (`auth_public_paths.go`) i objęta testem.
- Endpointy publiczne zwracają wyłącznie klucze publiczne albo dane podpisane: `/api/server-key`, `/api/server/pubkey`, `/api/telemetry/key`, `/api/quick-support/instance-keys`. Podpisy wykonuje serwer, a klucz prywatny nie opuszcza procesu.
- Sekrety zarejestrowane w katalogu ustawień (np. `telemetry_x25519_private`) są maskowane w `GET /api/config/{key}`.
- Ustawienia serwera i zarządzanie plikami wymagają uprawnienia `server.config`.

### 11.3 Znaleziska (do naprawy przed produkcją)

| # | Ważność | Opis | Wymagana naprawa |
|---|---|---|---|
| F1 | **Wysoka** | Panel Node: `/api/server-management/files/*` odczytuje i zapisuje dowolne pliki w dozwolonych katalogach. Zwykle są to `BETTERDESK_PATH` (domyślnie `/opt/rustdesk`, gdzie leży `id_ed25519`) oraz katalog konsoli (gdzie leży `.env`). Brak listy zakazanych plików. Osoba z `server.config` może odczytać klucz prywatny serwera i sekrety w postaci jawnej albo je nadpisać. | **Zablokować** odczyt i zapis `id_ed25519` i `.env` (denylist po nazwach i katalogach kluczy). Katalog kluczy nie może być dozwolonym rootem. |
| F2 | **Wysoka** | `browser_agent_vapid_private` jest zapisywany w bazie, ale nie figuruje w katalogu ustawień jako sekret. `GET /api/config/browser_agent_vapid_private` zwraca go jawnie (uprawnienie `server.config`). | **Usunąć klucz z odpowiedzi API** (nie zwracać go wcale, także w postaci zamaskowanej) i zablokować jego nadpisanie przez API. |
| F3 | Średnia | Starsza trasa `/api/config/{key}` zwraca nieznane klucze bez maskowania (celowe zachowanie dla zgodności). Każdy przyszły sekret bez wpisu w katalogu wycieknie. | Odmawiać odczytu kluczy spoza katalogu albo wymusić wpis w katalogu przy zapisie. |
| F4 | **Wysoka** | F1 i F2 są dostępne z jednym uprawnieniem `server.config`, które obejmuje zbyt szeroki zakres (konfiguracja serwera i dostęp do materiału kluczy prywatnych). | **Zawęzić `server.config`**, tak by nie obejmowało kluczy prywatnych. Blokada działa na poziomie serwisu i handlera, niezależnie od roli. |

Uwaga: w nowym modelu (sekcja 6) uprawnienie `server.config` ma **Administrator**. Naprawa F1, F2 i F4 dotyczy więc jego konta i jest wymagana niezależnie od roli: żadna rola, także Administrator i `super_admin`, nie może odczytać ani nadpisać klucza prywatnego przez API.

### 11.4 Ograniczenia pierwszego przeglądu
- Pierwszy przegląd był statyczny (kod i testy). Nie wykonano testów dynamicznych ani testu penetracyjnego. Wymóg testów dynamicznych znajduje się w 11.5.
- Nie zweryfikowano w pełni: `/api/pairing/config` (zwraca konfigurację po kodzie parowania), `/api/browser-agents/pending`, `/api/devices/self/*`, endpointy WebSocket oraz ochronę CSRF w panelu Node.
- Nie sprawdzono pojedynczo wszystkich tras API. Nowy panel klienta (sekcja 5) nie był objęty przeglądem, bo jeszcze nie istnieje.

### 11.5 Kryteria akceptacji audytu
- Każdy endpoint jest albo na liście publicznej z uzasadnieniem, albo ma wymuszoną autoryzację. Test parzystości pilnuje obu kierunków.
- **Testy dynamiczne** na uruchomionej instancji, nie tylko przegląd statyczny:
  - żądania bez uwierzytelnienia do każdej trasy spoza listy publicznej zwracają 401 lub 403,
  - macierz kont (Administrator, User z `0`/`1`/`2`, Pro, helpdesk) względem wszystkich grup tras,
  - próby odczytu i zapisu `id_ed25519` i `.env` przez panel plików (ścieżki bezwzględne, `..`, symlinki, kodowanie, zmiana wielkości liter),
  - `GET /api/config/{key}` dla każdego klucza zapisanego w bazie nie zwraca żadnego sekretu,
  - panel klienta: żadna trasa administratora nie odpowiada, a konto helpdesk nie widzi cudzych zgłoszeń ani ich czatów (IDOR),
  - konto administratora firmy: widzi tylko zgłoszenia, raporty i rejestr połączeń własnej firmy, nie może zmieniać cudzych zgłoszeń ani pisać w ich czatach, a szkice raportów AI są dla niego niewidoczne,
  - czat i połączenia: zapis oraz inicjowanie połączenia przez obserwatora, Usera bez przypisania i osobę z uprawnieniem `1` jest odrzucane, połączenie przed rozpoczęciem realizacji jest odrzucane, połączenie nienadzorowane bez powodu jest odrzucane, wpisu rejestru połączeń nie da się zmienić ani usunąć, a przypisanie osoby bez uprawnienia `2` do Helpdesku się nie udaje.
- Test regresji: odczyt `id_ed25519`, `.env` i kluczy VAPID przez API jest niemożliwy, także dla `super_admin`.
- Żadne sekrety nie pojawiają się w logach. Potwierdza to test lub przegląd wyjścia logów.
- Operacje na plikach serwera i zmiany sekretów są zapisywane w audycie.

---

## 12. Zgłoszenia, czat i połączenia w ticketach

Sekcja opisuje cały obieg ticketa: utworzenie (dwa kanały), dwustronny czat, rozpoczęcie realizacji z licznikiem czasu, dwa tryby połączenia z klientem i dołączanie kolejnych pomocników.

### 12.1 Tworzenie zgłoszeń (dwa kanały)
Użytkownik helpdesk (konto helpdesk, sekcja 6.5) tworzy zgłoszenie na jeden z dwóch sposobów. Oba dają ten sam ticket, ten sam wątek czatu i trafiają do tej samej kolejki w panelu administratorów:
- **Publiczny panel webowy** (panel klienta, sekcja 5) — formularz zgłoszenia i czat w przeglądarce.
- **Przycisk „zgłoś pomoc” w kliencie BetterDesk** — otwiera **zewnętrzne, przesuwalne okienko** (osobne okno, nie osadzone w oknie zdalnego pulpitu), w którym użytkownik podaje:
  - **opis** problemu własnymi słowami,
  - **zrzut ekranu** błędu (automatyczny albo zaznaczenie fragmentu, sekcja 3),
  - **logi systemowe** — opcja **domyślnie włączona** (użytkownik może ją wyłączyć), z zachowaniem limitu ostatnich 2–3 godzin z sekcji 3, bez całej historii zdarzeń.
- Okienko zostaje otwarte w trakcie obsługi i służy też jako czat po stronie klienta oraz miejsce akceptacji połączenia nadzorowanego (sekcja 12.4).
- Zgłoszenie z klienta jest powiązane z urządzeniem, firmą i osobą (imię i nazwisko, sekcja 9), dzięki czemu nie trzeba ich wpisywać ręcznie.

### 12.2 Uczestnicy i role w ticketcie
- **Zgłaszający** — konto helpdesk (panel klienta) albo użytkownik klienta BetterDesk. Widzi i pisze wyłącznie w swoich zgłoszeniach.
- **Prowadzący** — osoba z `read+write` do Helpdesku (Administrator albo User z poziomem `2`), która **rozpoczęła realizację** ticketa. Informacja, kto rozpoczął ticket, jest zawsze widoczna w nagłówku czatu dla wszystkich uczestników, także dla zgłaszającego.
- **Przypisany** — inny pomocnik, którego prowadzący albo Administrator przypisał do ticketa (sekcja 12.5). Może pisać i łączyć się z klientem.
- **Obserwator** — inna osoba z dostępem do Helpdesku w panelu administratorów (`read`). Widzi zgłoszenie i może dołączyć do czatu w trybie podglądu, ale **nie pisze** i nie łączy się z klientem.
- Zasada: **nie każdy pisze do każdego**. Pisać mogą wyłącznie zgłaszający, prowadzący i przypisani. Pozostałe osoby odzywają się dopiero po przypisaniu.

### 12.3 Dwustronny czat
- Czat jest **domyślnie dostępny w każdym tickecie** i jest **dwustronny**: między zgłaszającym a prowadzącym (oraz przypisanymi).
- To **jeden wątek**, widoczny **jednocześnie** na stronie helpdesku (panel klienta) i w okienku klienta BetterDesk. Wiadomość napisana w jednym miejscu pojawia się w drugim.
- Czat webowy po stronie klienta w publicznym panelu jest w zakresie i działa w obrębie własnych zgłoszeń konta helpdesk (sekcja 6.5).
- Nowe wiadomości wywołują powiadomienia (etap powiadomień).
- Po zamknięciu zgłoszenia czat zostaje jako historia tylko do odczytu.

### 12.4 Rozpoczęcie realizacji, licznik czasu i połączenie
Pracę nad zgłoszeniem prowadzi osoba z `read+write` w panelu administratorów (serwerowy panel za firewallem, sekcja 5):
1. Klika zgłoszenie w kolejce i **przegląda szczegóły** (opis, zrzut, logi, dane urządzenia i firmy).
2. **Rozpoczyna realizację** (wymóg workflow z sekcji 4). Dopiero wtedy:
   - **startuje licznik czasu** obsługi ticketa (podstawa raportów z sekcji 13),
   - ticket zmienia status na „w toku”, a osoba rozpoczynająca zostaje prowadzącym,
   - pojawiają się **dwie opcje połączenia** z komputerem klienta.
3. **Połączenie nadzorowane** — zgłaszający widzi, że ktoś się łączy, i je zatwierdza: wpisuje **hasło** albo klika **„akceptuj”** w okienku w kliencie incoming-only. Bez akceptacji sesja się nie rozpoczyna.
4. **Połączenie nienadzorowane** — bez akcji użytkownika po stronie klienta. Służy sytuacji, gdy zgłaszający odszedł od komputera i nie może potwierdzić połączenia. **Obie opcje (nadzorowane i nienadzorowane) są domyślnie dostępne** po rozpoczęciu realizacji. Operator może je ograniczyć politykami (np. wyłączyć nienadzorowane dla wybranej firmy), ale to ograniczenie nie jest domyślne.
- Żadne połączenie nie może zostać zainicjowane przed rozpoczęciem realizacji ani przez osobę bez prawa zapisu. Sprawdzenie odbywa się po stronie serwera.

#### Rejestr połączeń w tickecie
- Każde połączenie jest zapisywane w tickecie z informacją: **tryb** (nadzorowane / nienadzorowane), **kto** się połączył (prowadzący albo przypisany), **kiedy** (początek, koniec, czas trwania) i, dla nadzorowanego, sposób potwierdzenia (hasło / „akceptuj”).
- **Połączenie nienadzorowane**: w historii ticketa jest oznaczone **ikonką informacji**. Po **najechaniu** wyświetla się **powód** użycia, np. „osoba musiała odejść od stanowiska”. Powód podaje osoba inicjująca połączenie przy jego starcie (krótkie pole tekstowe, wymagane przy trybie nienadzorowanym, z kilkoma gotowymi powodami do wyboru) — do potwierdzenia przy projektowaniu.
- Wpis w rejestrze jest **niezmienny** (tylko do odczytu, także dla osoby, która go utworzyła), widoczny dla zgłaszającego w jego wątku, w audycie oraz w trybie tylko do odczytu dla kont administratora firmy tej firmy (sekcja 6.6). Zmiany polityk nie modyfikują wpisów historycznych.
- **Podgląd historii połączeń** ticketa (z filtrem trybu) służy jako **uzasadnienie dla firm**, które wymagają wyjaśnienia użycia dostępu nienadzorowanego: każdy taki dostęp ma w tickecie czas, osobę i powód.

### 12.5 Dołączanie kolejnych pomocników
- Inny pomocnik z uprawnieniami Helpdesku jest dołączany przyciskiem **„przypisz osobę”** w tickecie. Przypisać można wyłącznie osobę z uprawnieniem `2` do Helpdesku (sekcja 6.2). Uprawnienie `1` nie daje zapisu ani połączeń.
- Przypisywać może **prowadzący** oraz **Administrator z najwyższymi uprawnieniami**, który może przypisywać osoby do dowolnych **otwartych** ticketów, także rozpoczętych przez kogoś innego, i przypisać siebie.
- Po przypisaniu osoba:
  - **dostaje dostęp** do ticketa,
  - **może pisać** w czacie (np. „muszę pana na chwilę zostawić, zajmie się panem kolega”),
  - **może się połączyć z klientem** jako **dodatkowa osoba** z **własnymi, unikalnymi ustawieniami sesji** (jak w RustDesk: kilka osób w jednej sesji, każda z osobnymi uprawnieniami i ustawieniami). Dostępne uprawnienia sesji ograniczają ustawienia klienta i polityka firmy.
- Przypisanie **nie zmienia** informacji, kto rozpoczął ticket. Zdjęcie przypisania odbiera prawo zapisu i prawo do nowych połączeń.
- Każde przypisanie i zdjęcie przypisania jest zapisywane w audycie i widoczne w czacie jako wpis systemowy (kto, kogo i kiedy), także dla zgłaszającego.

### 12.6 Bezpieczeństwo (wymagane)
- Dostęp do wątku i do akcji połączenia jest sprawdzany **po stronie serwera** przy każdym żądaniu. Konto helpdesk czyta i pisze wyłącznie w swoich zgłoszeniach; cudze zgłoszenia i zgłoszenia innych firm są odrzucane (ochrona przed IDOR).
- Zapis i połączenia mają tylko prowadzący i przypisani (zgłaszający tylko piszą). Obserwator, User bez przypisania i osoba z uprawnieniem `1` są odrzucani także przy bezpośrednim wywołaniu API.
- Wiadomości mają limit długości i częstotliwości oraz są escapowane przy wyświetlaniu (ochrona przed XSS). Panel publiczny podlega zasadom z sekcji 5 (CSRF, limity żądań).
- Okienko klienta komunikuje się z serwerem przez konfigurację z chronionego magazynu (sekcja 10); nie przechowuje kluczy serwera.
- Treść czatu jest daną wejściową dla raportów AI (sekcja 13) i podlega zasadom prywatności z tamtej sekcji.

### 12.7 Rejestrowanie czasu i treści sesji — ODŁOŻONE
- **Nagrywanie sesji NIE wchodzi do planu na ten etap.** Nie implementuj nagrywania wideo, keyframe'ów ani strumieniowania treści sesji.
- Obecnie dowodem czasu i trybu połączenia jest wyłącznie **rejestr połączeń w tickecie** (sekcja 12.4: tryb, osoba, początek, koniec, powód przy nienadzorowanym), licznik czasu ticketa i czat. Nie rejestrujemy treści sesji.
- Problem do rozwiązania w przyszłości: BetterDesk nie ma limitu czasu sesji (sesje mogą trwać godzinami); firmie trzeba **udowodnić**, że połączenie trwało konkretny czas i wykonywano na nim konkretne zadania lub naprawiano konkretne błędy; ticket powinien pozwalać **odtworzyć jedną sesję albo kilka powiązanych sesji**.
- **Zadanie (bez implementacji):** otworzyć **dyskusję na GitHubie** w repozytorium BetterDesk z pytaniem do społeczności o lekkie rozwiązanie (np. metadane sesji, keyframe'y, strumieniowanie z kompresją). Dyskusję otwiera operator po przeglądzie treści; publikowane teksty są po angielsku. Szkic:

```text
Title: How to record/prove duration and content of remote sessions in a lightweight way?

BetterDesk has no session time limit, so remote sessions can last for hours.
For helpdesk use we need to prove to a customer company that a connection lasted
a specific time and that specific tasks were done / specific errors were fixed.
A ticket should let us reconstruct one session or several linked sessions.

Full video recording looks too heavy. What lightweight approaches would you suggest?
Ideas we are considering: session metadata (who, when, mode, duration, window/app
titles), periodic keyframes/screenshots, compressed streaming, event/command logs.
We are asking for ideas only - nothing is being implemented yet.
Constraints: privacy (GDPR), small storage footprint, tamper-evident records.
```

- Szkic nie zawiera żadnych danych poufnych (adresów, kluczy, nazw firm). Wynik dyskusji może zostać nowym etapem planu po decyzji operatora.

---

## 13. Raporty czasu pracy i integracja AI

### 13.1 Równoległe zadania w tle
- System pozwala uruchamiać **wiele równoległych zadań pomocy w tle**, nawet dla **jednego użytkownika** (np. 10 próśb o pomoc rozpoczętych naraz).
- Każde zadanie ma własny status i komunikat startowy, np. „Rozpoczynam analizę”.
- Po zakończeniu zadania pojawia się komunikat z prośbą o wpisanie **raportu czasu pracy**.

### 13.2 Integracja AI
- W ustawieniach BetterDeska można podłączyć dostawcę AI: **lokalną Ollamę** na serwerze BetterDesk, z opcją podłączenia **zewnętrznego API** (Ollama, OpenAI lub inne zgodne).
- Model generuje raport na podstawie:
  - treści czatu,
  - wykonanych kroków i komend,
  - metadanych połączeń z rejestru w tickecie (tryb, osoba, czas; sekcja 12.4).
- **ODŁOŻONE:** analiza nagrań wideo z sesji (np. modelem Qwen) jest poza zakresem tego etapu, bo nagrywanie sesji nie wchodzi do planu (sekcja 12.7).
- Raport określa:
  - **co zostało wykonane**,
  - **poziom skomplikowania** problemu,
  - **czy problem został rozwiązany**,
  - **czy problem może się powtórzyć**.
- Forma raportu do wyboru w ustawieniach:
  - **szczegółowy** — z komend / logu terminala i opisu kroków,
  - **zwięzły** — wyłącznie informacja, czy problem rozwiązano, bez szczegółów technicznych.
- Celem jest **ułatwienie pracy administratorom** — raport ma skracać czas dokumentowania zgłoszeń.

### 13.3 Zasady bezpieczeństwa i prywatności (wymagane)
- Zewnętrzni dostawcy AI są **wyłączone domyślnie**; włączenie wymaga świadomej zgody administratora w ustawieniach.
- Do modelu trafia **wyłącznie minimum danych** potrzebnych do raportu. Treść czatu i rejestr połączeń nie opuszczają serwera BetterDesk bez zgody administratora.
- Raport AI jest **szkicem**: administrator go przegląda i zatwierdza przed zapisem. Model **nie zamyka zgłoszeń** samodzielnie.
- Klucze API są przechowywane bezpiecznie — nie trafiają do logów i nie są ponownie wyświetlane w interfejsie po zapisaniu.
- Informacja o możliwej analizie czatu i rejestru połączeń przez AI musi być widoczna dla klienta (zgodność z RODO).

---

## 14. Plan iteracyjny

Jeden prompt nie zrealizuje całości. Pracuj etapami, w tej kolejności, dbając o stabilność, testy i możliwość wdrożenia przez wbudowaną aktualizację panelu. **Teraz pierwszy jest etap użytkowników (etap 2).**

1. **Architektura i model danych** — firmy (tenants), limity miejsc (seaty), konta firmowe (imię, nazwisko, e-mail, hasło ze zmianą przy pierwszym logowaniu), schemat zgłoszeń, czatu, załączników i czasu obsługi. Firmy da się odtworzyć jako przypisanie do grupy; urządzenia da się przypisywać nie tylko do grup.
2. **Model trzech kont i migracja** — Administrator, User (`0` / `1` / `2` per obszar, w tym Helpdesk), Konto Pro (API, kompatybilne z BetterDesk Client i RustDesk, odcięte od panelu). Migracja ról **w tle** przy aktualizacji do Next 4.0, także na `dev`: hasła i pozostałe dane kont bez zmian, modal poaktualizacyjny dla Administratora i osób zarządzających użytkownikami, przełączniki uprawnień w edycji Usera. Dodatkowo nowy typ konta helpdesk (zgłaszający), niepowstający z migracji (sekcja 6.5).
3. **Backend, porty, domeny i instalatory** — dwa osobne panele (sekcja 5): panel administratorów na porcie `5443` (self-signed lub własny certyfikat), dostępny wyłącznie w sieci lokalnej i nieopublikowany na zewnątrz; panel klienta jako osobna aplikacja publiczna na własnym porcie per firma; instalatory (`betterdesk.sh`, `betterdesk.ps1`, reverse proxy / TLS) wystawiające panel klienta na oddzielnej domenie (np. `helpdesk.nazwafirmy.pl`).
4. **Grupy firmowe i automatyczna rejestracja klienta** — grupy ręczne i firmowe, unikalny link pobrania per firma, przycisk rejestracji po instalacji, automatyczne przypisanie do grupy firmowej wyznaczane po stronie serwera, limity miejsc i zatwierdzanie nadwyżki przez administratora (sekcja 9).
5. **Hybrydowa budowa klientów** — GitHub buduje bazowe binarki Linux, Windows i macOS raz na aktualizację, bez konfiguracji i bez kluczy serwera; serwer generuje własną konfigurację łączności; instalator (MSI, pakiet per dystrybucja, format macOS) prowadzi użytkownika i chowa konfigurację w DPAPI albo keyringu; para kluczy publiczny klienta i publiczny serwera; ban i odświeżenie tokenu; aktualizacja klienta z własnego serwera (sekcja 10).
6. **Panel klienta i firmy** — publiczny panel klienta dla konta helpdesk (podgląd własnych zgłoszeń, tworzenie nowych i czat w ramach własnych zgłoszeń — nic poza helpdeskiem, bezwzględne rozdzielenie od panelu administratorów, sekcja 6.5; czat powstaje w etapie 8), samoobsługa kont w limicie miejsc, tworzenie kont dla firm i rejestracja użytkowników przez operatorów BetterDesk (konta niebędące kontami helpdesk), tworzenie zgłoszenia (opis, preferowany czas pomocy, załączniki), egzekwowanie uprawnień `read` / `write` w panelu administratorów także przy bezpośrednim wejściu na URL.
7. **Panel pomocników i administratorów** — priorytet, podgląd, potwierdzanie błędu, wymóg rozpoczęcia zadania przed pomocą, statusy (nowe / w toku / zakończone), czas trwania ticketa, pochodzenie z firmy. Interfejs w obecnym UX 3.5 BetterDeska, bez kopiowania strony referencyjnej.
8. **Zgłoszenia, czat i obieg ticketa** — dwa kanały zgłoszeń (publiczny panel webowy oraz przycisk „zgłoś pomoc” w kliencie z zewnętrznym przesuwalnym okienkiem: opis, zrzut, logi domyślnie włączone); domyślny dwustronny czat w każdym tickecie, jeden wątek widoczny jednocześnie na stronie helpdesku i w okienku klienta; rozpoczęcie realizacji przez osobę z `read+write` uruchamia licznik czasu i odblokowuje połączenie nadzorowane (hasło lub „akceptuj” w okienku klienta incoming-only) oraz nienadzorowane (obie domyślnie dostępne; nienadzorowane na sytuację, gdy zgłaszający odszedł od komputera); rejestr połączeń w tickecie z trybem, osobą i czasem oraz ikonką informacji z powodem przy nienadzorowanym (niezmienny, podgląd historii jako uzasadnienie dla firm); przycisk „przypisz osobę” (prowadzący albo Administrator; osoba z uprawnieniem `2`) daje dostęp do ticketa, pisanie i połączenie jako dodatkowa osoba z własnymi ustawieniami sesji, jak w RustDesk; zawsze widać, kto rozpoczął ticket; obserwatorzy tylko do podglądu; wpisy systemowe i audyt; kontrola dostępu po stronie serwera i testy IDOR (sekcja 12). Okienko i połączenia po stronie klienta dopełnia etap 9, a mechanikę sesji etap 11.
9. **Integracja z klientem desktopowym** — przycisk „zgłoś pomoc” w BetterDesk Client otwierający zewnętrzne przesuwalne okienko (i zgodność konta Pro z klientem RustDesk): opis własnymi słowami, automatyczny zrzut ekranu lub zaznaczenie fragmentu, inteligentne logi Windows z ostatnich 2–3 godzin (domyślnie włączone), czat tego samego wątku co na stronie helpdesku oraz akceptacja połączenia nadzorowanego w kliencie incoming-only (sekcja 12.1, 12.3, 12.4).
10. **Powiadomienia** — automatyczne powiadomienia o zmianach statusu i o zakończeniu zgłoszenia.
11. **Automatyczne łączenie** — połączenie zdalne do komputera klienta bezpośrednio z obsługiwanego zgłoszenia, dopiero po rozpoczęciu zadania: tryb nadzorowany (hasło lub „akceptuj”) i nienadzorowany (oba domyślnie dostępne; każde połączenie trafia do niezmiennego rejestru w tickecie, a przy nienadzorowanym wymagany jest powód widoczny po najechaniu na ikonkę informacji), oraz dołączanie przypisanych pomocników jako dodatkowych osób z własnymi ustawieniami sesji (sekcja 12.4, 12.5).
12. **Raporty czasu pracy i integracja AI** — równoległe zadania w tle z komunikatem startowym, prośba o raport po zakończeniu, konfiguracja dostawcy AI (lokalna Ollama lub zewnętrzne API), raport szczegółowy albo zwięzły, zgody i minimalizacja danych (sekcja 13). Zależy od czatu (etap 8) i rejestru połączeń (etapy 8 i 11); nagrania sesji są odłożone (sekcja 12.7).
13. **PRIORYTETOWY: krytyczne luki z audytu API (przed produkcją)** — (a) zablokować odczyt i nadpisywanie `id_ed25519` i `.env` w panelu plików Node; (b) usunąć klucz VAPID z odpowiedzi API (`/api/config`), także w postaci zamaskowanej, i zablokować jego nadpisanie; (c) zawęzić `server.config`, tak by nie obejmowało materiału kluczy prywatnych dla żadnej roli; (d) wykonać dynamiczne testy endpointów, nie tylko przegląd statyczny, w tym macierz kont, panel klienta i rozdzielenie konta helpdesk; dodatkowo F3 i ścieżki nieobjęte pierwszym przeglądem (`/api/pairing/config`, `/api/browser-agents/pending`, `/api/devices/self/*`, WebSocket, CSRF) (sekcja 11). Naprawy (a)–(c) wykonaj zanim cokolwiek zostanie wystawione publicznie (etapy 3 i 6); testy dynamiczne (d) kończą się przed produkcją. Etap blokuje wdrożenie produkcyjne.
14. **Helpdesk jako całość** — spięcie powyższych etapów, testy end-to-end, dokumentacja. Strona `https://store.codervent.com/ticketly-tanstack/customers/companies` jest wyłącznie poglądową listą funkcji.
15. **PRZYSZŁY: konto „administrator firmy”** — nowy typ konta poza trzema kontami i kontem helpdesk. Lista takich kont tworzona w zakładce firmy (z widocznym dostępem do raportów); osoba z kontem przegląda (tylko odczyt) wszystkie zgłoszenia pracowników swojej firmy wraz ze statusami i rejestrem połączeń (tryb, osoba, czas, powód użycia dostępu nienadzorowanego), tworzy własne zgłoszenia przez panel webowy i klienta BetterDesk oraz odczytuje zatwierdzone raporty pracy i czas obsługi — aby firma mogła uzasadnić godziny (np. 300 h w miesiącu); bezwzględne ograniczenie do jednej firmy i egzekwowanie po stronie serwera (sekcja 6.6). Etap po etapie 14, niezależny od obecnych etapów; wymaga rozstrzygnięcia pytań z sekcji 6.6.
16. **ZADANIE (bez implementacji): dyskusja na GitHubie o rejestrowaniu czasu i treści sesji** — otworzyć dyskusję w repozytorium BetterDesk (szkic po angielsku w sekcji 12.7) z pytaniem o lekkie rozwiązanie (metadane sesji, keyframe'y, strumieniowanie z kompresją). Nagrywanie sesji jest **ODŁOŻONE** i nie wchodzi do żadnego z etapów 1–15. Nie blokuje innych etapów.

---

## 15. Prompt startowy (do skopiowania)

```text
Przeczytaj i przeanalizuj plan w pliku betterdesk-next-4.0-helpdesk-prompt.md (katalog główny repozytorium BetterDesk). To jest plan źródłowy BetterDesk Next 4.0 — nie zaczynaj implementacji, dopóki go nie przeczytasz.

Zakres, w skrócie: pełnoprawny helpdesk w stylu obecnego UX 3.5 (strona referencyjna to tylko lista funkcji, nie wzór interfejsu). Trzy konta zamiast siedmiu ról: Administrator, User z uprawnieniami 0/1/2 per obszar oraz Konto Pro kompatybilne z BetterDesk Client i RustDesk. Migracja ról automatycznie w tle przy aktualizacji, także na dev — hasła i dane kont bez zmian, potem modal dla administratora. Osobne porty i możliwość wystawienia helpdesku na własnej domenie. Dwa osobne panele: panel administratorów działa tylko w sieci lokalnej i nie jest publikowany na zewnątrz, a nowy panel klienta jest publiczny i przeznaczony dla konta helpdesk, które widzi wyłącznie własne zgłoszenia i może tworzyć nowe. Rozdzielenie jest bezwzględne i egzekwowane po stronie serwera, a zgłoszenia trafiają do administratorów i operatorów na serwerze BetterDesk. Konta firm zakłada sama firma albo operatorzy BetterDesk (osoby z wyższymi uprawnieniami, niebędące kontami helpdesk). Zgłoszenia powstają w publicznym panelu webowym albo przyciskiem „zgłoś pomoc” w kliencie BetterDesk (zewnętrzne przesuwalne okienko: opis, zrzut, logi systemowe domyślnie włączone). W każdym tickecie jest domyślnie dwustronny czat, ten sam wątek na stronie helpdesku i w okienku klienta; zawsze widać, kto rozpoczął ticket. Osoba z `read+write` w serwerowym panelu (za firewallem) rozpoczyna realizację: startuje licznik czasu i pojawiają się połączenie nadzorowane (hasło lub „akceptuj” w kliencie incoming-only) oraz nienadzorowane (obie domyślnie dostępne; nienadzorowane na sytuację, gdy zgłaszający odszedł od komputera). Każde połączenie jest zapisywane w tickecie z trybem, osobą i czasem, a przy nienadzorowanym ikonka informacji pokazuje po najechaniu powód (np. osoba musiała odejść od stanowiska); historia połączeń służy jako uzasadnienie dla firm wymagających wyjaśnienia dostępu nienadzorowanego. Kolejny pomocnik z uprawnieniem `2` do Helpdesku jest dołączany przyciskiem „przypisz osobę” (prowadzący albo Administrator z najwyższymi uprawnieniami), może pisać i łączyć się jako dodatkowa osoba z własnymi ustawieniami sesji, jak w RustDesk; inni mogą tylko oglądać. W przyszłości (etap 15, bez wpływu na obecne etapy) powstanie konto „administrator firmy”: lista takich kont w zakładce firmy; osoba z kontem przegląda tylko do odczytu wszystkie zgłoszenia pracowników firmy, ich statusy i rejestr połączeń, tworzy własne zgłoszenia (panel webowy i klient BetterDesk) i czyta zatwierdzone raporty pracy, aby firma mogła uzasadnić godziny. Nagrywanie sesji jest ODŁOŻONE i nie wchodzi do planu; dowodem jest rejestr połączeń w tickecie, a w planie jest tylko zadanie otwarcia dyskusji na GitHubie o lekkim rejestrowaniu czasu i treści sesji (bez implementacji). Bezpieczeństwo API (PRIORYTET przed produkcją): klucz prywatny serwera i sekrety nigdy nie wychodzą przez API ani logi; trzeba zablokować odczyt i zapis `id_ed25519` i `.env` w panelu plików, usunąć klucz VAPID z odpowiedzi `/api/config`, zawęzić `server.config` tak, by nie obejmowało kluczy prywatnych, i wykonać dynamiczne testy endpointów. Budowa klientów jest hybrydowa: GitHub buduje bazowe binarki Linux, Windows i macOS raz na aktualizację, bez konfiguracji i bez kluczy serwera. Serwer dokłada własną konfigurację łączności. Instalator (MSI, pakiet per dystrybucja, format macOS) prowadzi użytkownika i chowa konfigurację w DPAPI albo keyringu — nie zostawia jawnego pliku. Klient przy starcie czyta magazyn i łączy się. Klucz prywatny serwera zostaje na serwerze. Sesja bez walidacji kluczem serwera nie łączy się ponownie. Po wycieku helpdesk banuje klienta i wysyła odświeżenie tokenu; incoming-only aktualizuje się tylko ze swojego serwera. Użytkownik podaje imię i nazwisko, przypisanie do firmy działa automatycznie, a administrator może je poprawić. Grupy firmowe: każda firma ma unikalny link pobrania; po kliknięciu przycisku serwer sam przypisuje urządzenie do grupy firmowej na podstawie tokenu (klient nie wskazuje firmy), z limitem miejsc i zatwierdzaniem nadwyżki przez administratora. Zgłoszenie od klienta (opis, zrzut ekranu, logi Windows z 2–3 godzin), panel pomocników (statusy, czat, czas, wymóg rozpoczęcia zadania, automatyczne łączenie) i powiadomienia. Firmy da się odtworzyć jako przypisanie do grupy, ale na ten moment skupiamy się na użytkownikach. Równoległe zadania w tle z raportem czasu pracy generowanym przez AI (lokalna Ollama lub zewnętrzne API, raport szczegółowy albo zwięzły) — zewnętrzny dostawca tylko po świadomej zgodzie administratora, a raport to szkic zatwierdzany przez człowieka.

Etapy planu:
1. Architektura i model danych
2. Model trzech kont, migracja i konto helpdesk (użytkownicy — zalecany start)
3. Backend, porty, domeny i instalatory
4. Grupy firmowe i automatyczna rejestracja klienta
5. Hybrydowa budowa klientów (GitHub: binarki bazowe; serwer: konfiguracja w DPAPI/keyringu)
6. Panel klienta i firmy
7. Panel pomocników i administratorów
8. Zgłoszenia, czat i obieg ticketa (dwa kanały zgłoszeń, czat, licznik czasu, połączenie nadzorowane i nienadzorowane, przypisywanie osób)
9. Integracja z klientem desktopowym (RustDesk / BetterDesk Client)
10. Powiadomienia
11. Automatyczne łączenie
12. Raporty czasu pracy i integracja AI
13. PRIORYTETOWY audyt bezpieczeństwa API przed produkcją (luki F1–F4, testy dynamiczne; sekcja 11)
14. Helpdesk jako całość
15. PRZYSZŁY: konto „administrator firmy” (przegląd zgłoszeń firmy, tylko odczyt, własne zgłoszenia, raporty pracy; sekcja 6.6)
16. ZADANIE bez implementacji: dyskusja na GitHubie o rejestrowaniu czasu i treści sesji (nagrywanie sesji odłożone; sekcja 12.7)

Przedstaw zwięzłe podsumowanie zakresu po lekturze pliku i zapytaj, od którego etapu planu zacząć pracę.
```
