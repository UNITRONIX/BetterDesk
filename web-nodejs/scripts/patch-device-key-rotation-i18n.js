#!/usr/bin/env node
/**
 * One-off patch: device key rotation strings (a reinstalled or factory-reset
 * computer keeps its ID but presents a new key which an operator approves).
 *
 *   node web-nodejs/scripts/patch-device-key-rotation-i18n.js
 */
'use strict';

const fs = require('fs');
const path = require('path');

const LANG_DIR = path.join(__dirname, '..', 'lang');

const KEYS = [
    'device_detail.key_rotation_title',
    'device_detail.key_rotation_body',
    'device_detail.key_rotation_requested',
    'device_detail.key_rotation_approve',
    'device_detail.key_rotation_reject',
    'device_detail.key_rotation_reject_title',
    'device_detail.key_rotation_reject_confirm',
    'device_detail.key_rotation_approved',
    'device_detail.key_rotation_rejected',
    'devices.key_approve_failed',
    'devices.key_reject_failed',
];

// Value order follows KEYS.
const V = {
    en: [
        'New device key waiting for approval',
        'This computer was reinstalled or reset and presents a new key for the same ID. It stays offline until you accept the new key.',
        'Requested',
        'Approve new key',
        'Reject',
        'Reject the new key?',
        'The computer keeps its previous key and stays offline until it presents that key again or is enrolled from scratch.',
        'New key approved',
        'New key rejected',
        'The new key could not be approved.',
        'The new key could not be rejected.',
    ],
    pl: [
        'Nowy klucz urządzenia czeka na zatwierdzenie',
        'Ten komputer został przeinstalowany lub zresetowany i przedstawia nowy klucz dla tego samego ID. Pozostaje offline, dopóki nie zatwierdzisz nowego klucza.',
        'Zgłoszono',
        'Zatwierdź nowy klucz',
        'Odrzuć',
        'Odrzucić nowy klucz?',
        'Komputer zachowa poprzedni klucz i pozostanie offline, dopóki nie przedstawi go ponownie lub nie zostanie wdrożony od nowa.',
        'Nowy klucz zatwierdzony',
        'Nowy klucz odrzucony',
        'Nie udało się zatwierdzić nowego klucza.',
        'Nie udało się odrzucić nowego klucza.',
    ],
    de: [
        'Neuer Geräteschlüssel wartet auf Freigabe',
        'Dieser Computer wurde neu installiert oder zurückgesetzt und stellt einen neuen Schlüssel für dieselbe ID bereit. Er bleibt offline, bis Sie den neuen Schlüssel bestätigen.',
        'Angefragt',
        'Neuen Schlüssel bestätigen',
        'Ablehnen',
        'Neuen Schlüssel ablehnen?',
        'Der Computer behält seinen bisherigen Schlüssel und bleibt offline, bis er diesen erneut vorlegt oder neu eingebunden wird.',
        'Neuer Schlüssel bestätigt',
        'Neuer Schlüssel abgelehnt',
        'Der neue Schlüssel konnte nicht bestätigt werden.',
        'Der neue Schlüssel konnte nicht abgelehnt werden.',
    ],
    es: [
        'Nueva clave del dispositivo pendiente de aprobación',
        'Este equipo se reinstaló o se restableció y presenta una clave nueva para el mismo ID. Permanece desconectado hasta que apruebe la nueva clave.',
        'Solicitada',
        'Aprobar clave nueva',
        'Rechazar',
        '¿Rechazar la clave nueva?',
        'El equipo conserva su clave anterior y sigue desconectado hasta que la presente de nuevo o se vuelva a inscribir.',
        'Clave nueva aprobada',
        'Clave nueva rechazada',
        'No se pudo aprobar la clave nueva.',
        'No se pudo rechazar la clave nueva.',
    ],
    fr: [
        'Nouvelle clé d’appareil en attente d’approbation',
        'Cet ordinateur a été réinstallé ou réinitialisé et présente une nouvelle clé pour le même ID. Il reste hors ligne jusqu’à l’approbation de la nouvelle clé.',
        'Demandée',
        'Approuver la nouvelle clé',
        'Refuser',
        'Refuser la nouvelle clé ?',
        'L’ordinateur conserve sa clé précédente et reste hors ligne jusqu’à ce qu’il la présente à nouveau ou soit réenrôlé.',
        'Nouvelle clé approuvée',
        'Nouvelle clé refusée',
        'La nouvelle clé n’a pas pu être approuvée.',
        'La nouvelle clé n’a pas pu être refusée.',
    ],
    it: [
        'Nuova chiave del dispositivo in attesa di approvazione',
        'Questo computer è stato reinstallato o ripristinato e presenta una nuova chiave per lo stesso ID. Resta offline finché non approvi la nuova chiave.',
        'Richiesta',
        'Approva nuova chiave',
        'Rifiuta',
        'Rifiutare la nuova chiave?',
        'Il computer mantiene la chiave precedente e resta offline finché non la ripresenta o non viene registrato di nuovo.',
        'Nuova chiave approvata',
        'Nuova chiave rifiutata',
        'Impossibile approvare la nuova chiave.',
        'Impossibile rifiutare la nuova chiave.',
    ],
    nl: [
        'Nieuwe apparaatsleutel wacht op goedkeuring',
        'Deze computer is opnieuw geïnstalleerd of gereset en biedt een nieuwe sleutel voor hetzelfde ID aan. Hij blijft offline tot u de nieuwe sleutel goedkeurt.',
        'Aangevraagd',
        'Nieuwe sleutel goedkeuren',
        'Weigeren',
        'Nieuwe sleutel weigeren?',
        'De computer behoudt de vorige sleutel en blijft offline tot hij die opnieuw aanbiedt of opnieuw wordt aangemeld.',
        'Nieuwe sleutel goedgekeurd',
        'Nieuwe sleutel geweigerd',
        'De nieuwe sleutel kon niet worden goedgekeurd.',
        'De nieuwe sleutel kon niet worden geweigerd.',
    ],
    sv: [
        'Ny enhetsnyckel väntar på godkännande',
        'Den här datorn har installerats om eller återställts och visar en ny nyckel för samma ID. Den är offline tills du godkänner den nya nyckeln.',
        'Begärd',
        'Godkänn ny nyckel',
        'Avvisa',
        'Avvisa den nya nyckeln?',
        'Datorn behåller sin tidigare nyckel och är offline tills den visar den igen eller registreras på nytt.',
        'Ny nyckel godkänd',
        'Ny nyckel avvisad',
        'Den nya nyckeln kunde inte godkännas.',
        'Den nya nyckeln kunde inte avvisas.',
    ],
    da: [
        'Ny enhedsnøgle afventer godkendelse',
        'Denne computer er geninstalleret eller nulstillet og viser en ny nøgle til samme ID. Den forbliver offline, indtil du godkender den nye nøgle.',
        'Anmodet',
        'Godkend ny nøgle',
        'Afvis',
        'Afvis den nye nøgle?',
        'Computeren beholder sin tidligere nøgle og forbliver offline, indtil den viser den igen eller tilmeldes på ny.',
        'Ny nøgle godkendt',
        'Ny nøgle afvist',
        'Den nye nøgle kunne ikke godkendes.',
        'Den nye nøgle kunne ikke afvises.',
    ],
    nb: [
        'Ny enhetsnøkkel venter på godkjenning',
        'Denne datamaskinen er reinstalert eller tilbakestilt og viser en ny nøkkel for samme ID. Den er frakoblet til du godkjenner den nye nøkkelen.',
        'Forespurt',
        'Godkjenn ny nøkkel',
        'Avvis',
        'Avvise den nye nøkkelen?',
        'Datamaskinen beholder sin forrige nøkkel og er frakoblet til den viser den igjen eller registreres på nytt.',
        'Ny nøkkel godkjent',
        'Ny nøkkel avvist',
        'Den nye nøkkelen kunne ikke godkjennes.',
        'Den nye nøkkelen kunne ikke avvises.',
    ],
    fi: [
        'Uusi laitepääavain odottaa hyväksyntää',
        'Tämä tietokone on asennettu uudelleen tai palautettu ja tarjoaa uuden avaimen samalle ID:lle. Se pysyy offline-tilassa, kunnes hyväksyt uuden avaimen.',
        'Pyydetty',
        'Hyväksy uusi avain',
        'Hylkää',
        'Hylätäänkö uusi avain?',
        'Tietokone säilyttää aiemman avaimensa ja pysyy offline-tilassa, kunnes se esittää sen uudelleen tai liitetään alusta asti.',
        'Uusi avain hyväksytty',
        'Uusi avain hylätty',
        'Uutta avainta ei voitu hyväksyä.',
        'Uutta avainta ei voitu hylätä.',
    ],
    cs: [
        'Nový klíč zařízení čeká na schválení',
        'Tento počítač byl přeinstalován nebo obnoven a nabízí nový klíč pro stejné ID. Zůstane offline, dokud nový klíč neschválíte.',
        'Požádáno',
        'Schválit nový klíč',
        'Odmítnout',
        'Odmítnout nový klíč?',
        'Počítač si ponechá předchozí klíč a zůstane offline, dokud jej znovu nepředloží nebo nebude znovu zaregistrován.',
        'Nový klíč schválen',
        'Nový klíč odmítnut',
        'Nový klíč se nepodařilo schválit.',
        'Nový klíč se nepodařilo odmítnout.',
    ],
    hu: [
        'Új eszközkulcs vár jóváhagyásra',
        'Ezt a számítógépet újratelepítették vagy visszaállították, és új kulcsot kínál ugyanahhoz az ID-hez. Offline marad, amíg jóvá nem hagyja az új kulcsot.',
        'Kérve',
        'Új kulcs jóváhagyása',
        'Elutasítás',
        'Elutasítja az új kulcsot?',
        'A számítógép megtartja korábbi kulcsát, és offline marad, amíg újra be nem mutatja azt, vagy újra nem regisztrálják.',
        'Új kulcs jóváhagyva',
        'Új kulcs elutasítva',
        'Az új kulcsot nem sikerült jóváhagyni.',
        'Az új kulcsot nem sikerült elutasítani.',
    ],
    ro: [
        'Cheie nouă de dispozitiv în așteptarea aprobării',
        'Acest computer a fost reinstalat sau resetat și prezintă o cheie nouă pentru același ID. Rămâne offline până când aprobați cheia nouă.',
        'Solicitată',
        'Aprobă cheia nouă',
        'Respinge',
        'Respingeți cheia nouă?',
        'Computerul își păstrează cheia anterioară și rămâne offline până când o prezintă din nou sau este înrolat de la zero.',
        'Cheie nouă aprobată',
        'Cheie nouă respinsă',
        'Cheia nouă nu a putut fi aprobată.',
        'Cheia nouă nu a putut fi respinsă.',
    ],
    pt: [
        'Nova chave do dispositivo à espera de aprovação',
        'Este computador foi reinstalado ou reposto e apresenta uma nova chave para o mesmo ID. Fica offline até aprovar a nova chave.',
        'Pedida',
        'Aprovar nova chave',
        'Rejeitar',
        'Rejeitar a nova chave?',
        'O computador mantém a chave anterior e fica offline até a apresentar novamente ou ser inscrito de novo.',
        'Nova chave aprovada',
        'Nova chave rejeitada',
        'Não foi possível aprovar a nova chave.',
        'Não foi possível rejeitar a nova chave.',
    ],
    tr: [
        'Yeni cihaz anahtarı onay bekliyor',
        'Bu bilgisayar yeniden kuruldu veya sıfırlandı ve aynı ID için yeni bir anahtar sunuyor. Yeni anahtarı onaylayana kadar çevrimdışı kalır.',
        'İstendi',
        'Yeni anahtarı onayla',
        'Reddet',
        'Yeni anahtar reddedilsin mi?',
        'Bilgisayar önceki anahtarını korur ve anahtarı yeniden sunana veya baştan kaydedilene kadar çevrimdışı kalır.',
        'Yeni anahtar onaylandı',
        'Yeni anahtar reddedildi',
        'Yeni anahtar onaylanamadı.',
        'Yeni anahtar reddedilemedi.',
    ],
    uk: [
        'Новий ключ пристрою очікує схвалення',
        'Цей комп’ютер перевстановлено або скинуто, і він пропонує новий ключ для того самого ID. Він залишатиметься офлайн, доки ви не схвалите новий ключ.',
        'Запитано',
        'Схвалити новий ключ',
        'Відхилити',
        'Відхилити новий ключ?',
        'Комп’ютер збереже попередній ключ і залишатиметься офлайн, доки не надасть його знову або не буде зареєстрований заново.',
        'Новий ключ схвалено',
        'Новий ключ відхилено',
        'Не вдалося схвалити новий ключ.',
        'Не вдалося відхилити новий ключ.',
    ],
    ar: [
        'مفتاح جهاز جديد بانتظار الموافقة',
        'أُعيد تثبيت هذا الحاسوب أو إعادة ضبطه ويعرض مفتاحًا جديدًا لنفس المعرّف. يبقى غير متصل حتى توافق على المفتاح الجديد.',
        'تاريخ الطلب',
        'الموافقة على المفتاح الجديد',
        'رفض',
        'رفض المفتاح الجديد؟',
        'يحتفظ الحاسوب بمفتاحه السابق ويبقى غير متصل حتى يعرضه مجددًا أو يُسجَّل من جديد.',
        'تمت الموافقة على المفتاح الجديد',
        'تم رفض المفتاح الجديد',
        'تعذّرت الموافقة على المفتاح الجديد.',
        'تعذّر رفض المفتاح الجديد.',
    ],
    hi: [
        'नया डिवाइस कुंजी स्वीकृति की प्रतीक्षा में',
        'यह कंप्यूटर पुनः इंस्टॉल या रीसेट हुआ है और उसी ID के लिए नई कुंजी प्रस्तुत कर रहा है। नई कुंजी स्वीकार करने तक यह ऑफ़लाइन रहेगा।',
        'अनुरोधित',
        'नई कुंजी स्वीकार करें',
        'अस्वीकार करें',
        'नई कुंजी अस्वीकार करें?',
        'कंप्यूटर अपनी पिछली कुंजी रखेगा और तब तक ऑफ़लाइन रहेगा जब तक वह उसे फिर प्रस्तुत न करे या नए सिरे से नामांकित न हो।',
        'नई कुंजी स्वीकृत',
        'नई कुंजी अस्वीकृत',
        'नई कुंजी स्वीकार नहीं की जा सकी।',
        'नई कुंजी अस्वीकार नहीं की जा सकी।',
    ],
    id: [
        'Kunci perangkat baru menunggu persetujuan',
        'Komputer ini dipasang ulang atau direset dan menawarkan kunci baru untuk ID yang sama. Komputer tetap offline sampai Anda menyetujui kunci baru.',
        'Diminta',
        'Setujui kunci baru',
        'Tolak',
        'Tolak kunci baru?',
        'Komputer mempertahankan kunci sebelumnya dan tetap offline sampai menawarkannya lagi atau didaftarkan ulang.',
        'Kunci baru disetujui',
        'Kunci baru ditolak',
        'Kunci baru tidak dapat disetujui.',
        'Kunci baru tidak dapat ditolak.',
    ],
    ja: [
        '新しいデバイスキーの承認待ち',
        'このコンピューターは再インストールまたはリセットされ、同じ ID に対して新しいキーを提示しています。新しいキーを承認するまでオフラインのままです。',
        '申請日時',
        '新しいキーを承認',
        '拒否',
        '新しいキーを拒否しますか？',
        'コンピューターは以前のキーを保持し、そのキーを再提示するか再登録されるまでオフラインのままです。',
        '新しいキーを承認しました',
        '新しいキーを拒否しました',
        '新しいキーを承認できませんでした。',
        '新しいキーを拒否できませんでした。',
    ],
    ko: [
        '새 기기 키 승인 대기 중',
        '이 컴퓨터는 재설치 또는 초기화되어 같은 ID에 새 키를 제시합니다. 새 키를 승인할 때까지 오프라인 상태로 남습니다.',
        '요청 시각',
        '새 키 승인',
        '거부',
        '새 키를 거부하시겠습니까?',
        '컴퓨터는 이전 키를 유지하며, 해당 키를 다시 제시하거나 새로 등록될 때까지 오프라인 상태로 남습니다.',
        '새 키가 승인되었습니다',
        '새 키가 거부되었습니다',
        '새 키를 승인할 수 없습니다.',
        '새 키를 거부할 수 없습니다.',
    ],
    zh: [
        '新设备密钥等待批准',
        '此计算机已重新安装或重置，并为同一 ID 提供了新密钥。在您批准新密钥之前，它将保持离线。',
        '请求时间',
        '批准新密钥',
        '拒绝',
        '拒绝新密钥？',
        '该计算机将保留之前的密钥并保持离线，直到它再次提供该密钥或重新注册。',
        '新密钥已批准',
        '新密钥已拒绝',
        '无法批准新密钥。',
        '无法拒绝新密钥。',
    ],
    'zh-TW': [
        '新裝置金鑰等待核准',
        '此電腦已重新安裝或重設，並為相同 ID 提供新金鑰。在您核准新金鑰之前，它會保持離線。',
        '請求時間',
        '核准新金鑰',
        '拒絕',
        '拒絕新金鑰？',
        '該電腦會保留先前的金鑰並保持離線，直到它再次提供該金鑰或重新註冊。',
        '新金鑰已核准',
        '新金鑰已拒絕',
        '無法核准新金鑰。',
        '無法拒絕新金鑰。',
    ],
    vi: [
        'Khóa thiết bị mới đang chờ phê duyệt',
        'Máy tính này đã được cài lại hoặc đặt lại và đưa ra khóa mới cho cùng ID. Máy sẽ ngoại tuyến cho đến khi bạn phê duyệt khóa mới.',
        'Yêu cầu lúc',
        'Phê duyệt khóa mới',
        'Từ chối',
        'Từ chối khóa mới?',
        'Máy tính giữ khóa trước đó và ngoại tuyến cho đến khi đưa lại khóa đó hoặc được đăng ký lại.',
        'Đã phê duyệt khóa mới',
        'Đã từ chối khóa mới',
        'Không thể phê duyệt khóa mới.',
        'Không thể từ chối khóa mới.',
    ],
    th: [
        'คีย์อุปกรณ์ใหม่รอการอนุมัติ',
        'คอมพิวเตอร์นี้ติดตั้งใหม่หรือรีเซ็ตและเสนอคีย์ใหม่สำหรับ ID เดิม จะออฟไลน์จนกว่าคุณจะอนุมัติคีย์ใหม่',
        'ขอเมื่อ',
        'อนุมัติคีย์ใหม่',
        'ปฏิเสธ',
        'ปฏิเสธคีย์ใหม่หรือไม่?',
        'คอมพิวเตอร์จะเก็บคีย์เดิมและออฟไลน์จนกว่าจะเสนอคีย์นั้นอีกครั้งหรือลงทะเบียนใหม่',
        'อนุมัติคีย์ใหม่แล้ว',
        'ปฏิเสธคีย์ใหม่แล้ว',
        'ไม่สามารถอนุมัติคีย์ใหม่ได้',
        'ไม่สามารถปฏิเสธคีย์ใหม่ได้',
    ],
};

const files = fs.readdirSync(LANG_DIR).filter((f) => f.endsWith('.json'));

function setPath(obj, dotted, value) {
    const parts = String(dotted).split('.');
    let node = obj;
    for (let i = 0; i < parts.length - 1; i++) {
        const part = parts[i];
        if (part === '__proto__' || part === 'constructor' || part === 'prototype') return;
        const current = Object.prototype.hasOwnProperty.call(node, part) ? node[part] : undefined;
        if (!current || typeof current !== 'object') node[part] = {};
        node = node[part];
    }
    const last = parts[parts.length - 1];
    if (last === '__proto__' || last === 'constructor' || last === 'prototype') return;
    node[last] = value;
}

let written = 0;
const missing = [];
for (const file of files) {
    const code = file.replace(/\.json$/, '');
    const values = V[code];
    if (!values) {
        missing.push(code);
        continue;
    }
    if (values.length !== KEYS.length) {
        throw new Error(`${code}: expected ${KEYS.length} values, got ${values.length}`);
    }
    const full = path.join(LANG_DIR, file);
    const data = JSON.parse(fs.readFileSync(full, 'utf8'));
    KEYS.forEach((key, index) => setPath(data, key, values[index]));
    fs.writeFileSync(full, JSON.stringify(data, null, 4) + '\n', 'utf8');
    written++;
}

console.log(`Patched ${written} locale file(s).`);
if (missing.length) {
    console.log(`Missing bundle for: ${missing.join(', ')}`);
    process.exitCode = 1;
}
