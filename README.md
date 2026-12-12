<p align="center"><img src="packaging/icon/icon-256.png" width="96" alt="FastShare"></p>

<h1 align="center">FastShare</h1>

<p align="center">
Telefon ↔ bilgisayar ve bilgisayar ↔ bilgisayar arasında <b>kod ile eşleşip</b>, aracı sunucu olmadan,
<b>doğrudan</b> ve <b>uçtan uca şifreli</b> metin ve dosya aktarımı.<br>
Kurulum gerektirmez: USB bellekten Windows, macOS ve Linux'ta çalışır. Android uygulaması da vardır.
</p>

---

## İndir

| | |
|---|---|
| 💾 **USB paketi (Windows + macOS + Linux)** | [FastShare-USB.zip](https://github.com/kursatkaankara/fast_share/releases/latest/download/FastShare-USB.zip) |
| 📱 **Android uygulaması** | [FastShare.apk](https://github.com/kursatkaankara/fast_share/releases/latest/download/FastShare.apk) |
| Yalnızca Windows | [FastShare-Windows.exe](https://github.com/kursatkaankara/fast_share/releases/latest/download/FastShare-Windows.exe) |
| Yalnızca macOS | [FastShare-macOS.zip](https://github.com/kursatkaankara/fast_share/releases/latest/download/FastShare-macOS.zip) |
| Yalnızca Linux | [x64](https://github.com/kursatkaankara/fast_share/releases/latest/download/FastShare-Linux-x64) · [ARM64](https://github.com/kursatkaankara/fast_share/releases/latest/download/FastShare-Linux-ARM64) |

Tüm sürümler: [Releases](https://github.com/kursatkaankara/fast_share/releases). Dosyalar GitHub Actions ile bu depodaki kaynak koddan derlenir.

## Özellikler

- **Kod ile eşleşme:** Bir cihazda 6 haneli kod oluşturun, diğerinde girin. Hepsi bu.
- **Sunucusuz:** Aynı ağdaki cihazlar yerel ağda birbirini bulur; farklı ağlardaki cihazlar BitTorrent DHT ağı üzerinden buluşup **doğrudan** bağlanır. Verileriniz hiçbir sunucuya uğramaz.
- **Uçtan uca şifreli:** TLS 1.3 / QUIC üzerinde, eşleşme koduyla doğrulanan PAKE (CPace) anahtar değişimi. Kodu bilmeyen kimse araya giremez.
- **Hızlı:** Aktarım bağlantının verebildiği hızda yapılır, iki yönlü ve aynı anda birden fazla dosya. Ara sunucu olmadığı için yerel ağda internet hızına takılmaz.
- **Hazır metin kutusu:** Kopyaladığınız kısa metni tek dokunuşla gönderin; gelen metin isterseniz otomatik panoya kopyalanır.
- **Dosya / klasör gönderme:** Dosya seçici, sürükle-bırak, panodan yapıştırma (ekran görüntüsü dahil), klasörler alt klasörleriyle.
- **Taşınabilir:** Tek dosya, kurulum yok, ek kütüphane yok. Ayarlar USB'de (`FastShare-Data`) durur.
- **Android:** "Paylaş" menüsünden doğrudan FastShare'e gönderme, arka planda süren aktarımlar, bildirimler.
- **Koptuğunda yeniden bağlanır:** Wi-Fi değişse ya da bağlantı kopsa aynı kodla kendiliğinden yeniden bağlanır.
- **Bluetooth modu (internetsiz):** İnternet ya da Wi-Fi olmadan, yakındaki cihazla Bluetooth üzerinden aktarım. Cihazlar bir kez kodla eşleştirilir; sonraki bağlantılarda kod gerekmez. macOS 13+ ve Android 10+ cihazlarda çalışır.

## Kullanım

### Bilgisayarda (USB bellekten)

1. [FastShare-USB.zip](https://github.com/kursatkaankara/fast_share/releases/latest/download/FastShare-USB.zip) dosyasını USB belleğe açın. İçinde `FastShare` klasörü çıkar:

   ```
   FastShare/
   ├── FastShare.exe          ← Windows
   ├── FastShare.app          ← macOS (Apple Silicon + Intel)
   ├── FastShare-Linux.sh     ← Linux başlatıcı
   ├── bin/                   ← Linux programları (x64, ARM64)
   └── BENIOKU.txt
   ```

2. USB'yi herhangi bir bilgisayara takın ve sisteminize uygun dosyayı açın:
   - **Windows:** `FastShare.exe`'ye çift tıklayın.
   - **macOS:** `FastShare.app`'i açın. İlk açılışta "Apple … doğrulayamadı" uyarısı çıkarsa [aşağıdaki nota](#güvenlik-notları-ve-sınırlar) bakın. FastShare çalışırken menü çubuğunda simgesi görünür; arayüzü yeniden açmak ya da programı kapatmak için bu simgeyi (veya `FastShare.app`'i tekrar açmayı) kullanabilirsiniz.
   - **Linux:** USB klasöründe bir terminal açıp `sh FastShare-Linux.sh` çalıştırın.
3. Arayüz tarayıcıda açılır. **Kod oluştur** ya da **Kod gir → Bağlan**.

Gelen dosyalar varsayılan olarak bilgisayarın `İndirilenler/FastShare` klasörüne kaydedilir. Ayarlar'dan USB'deki `Alinanlar` klasörünü ya da başka bir klasörü seçebilirsiniz.

### Telefonda (Android 7.0+, Bluetooth modu için 10+)

1. [FastShare.apk](https://github.com/kursatkaankara/fast_share/releases/latest/download/FastShare.apk) dosyasını telefonda indirip açın (gerekirse "bilinmeyen kaynaklardan yüklemeye" izin verin).
2. **Kod oluştur** ya da kodu girip **Bağlan**.
3. Bağlanınca metin kutusuna yazın / yapıştırın ve **Gönder**'e basın ya da **Dosya seç ve gönder** ile dosya gönderin. Başka uygulamalardaki **Paylaş → FastShare** da çalışır.

Gelen dosyalar telefonda `İndirilenler/FastShare` klasörüne kaydedilir.

### Bluetooth modu (internet ve Wi-Fi olmadan)

Ana ekrandaki **Wi-Fi / İnternet | Bluetooth** seçicisiyle bağlantı yöntemini seçin. Seçim hatırlanır ve siz değiştirene kadar o yöntem kullanılır; iki yöntem aynı anda kullanılmaz.

1. İki cihazda da **Bluetooth**'u seçin (Bluetooth açık olmalı; ilk seferde Bluetooth / "Yakındaki cihazlar" izni istenir).
2. **İlk eşleştirme**, bir kez: bir cihazda **Kod oluştur**, diğerinde kodu girip **Bağlan**. Cihazlar birbirini **Eşleşmiş cihazlar** listesine kaydeder.
3. Sonraki seferlerde kod gerekmez: program açıldığında eşleşmiş cihaz kendiliğinden aranır (3 dakika). Bulunamazsa **Bağlan**'a dokunun. Bağlantı koparsa yeniden kendisi bağlanır.
4. Bir eşleşmeyi listeden **Kaldır** ile silebilirsiniz.

Notlar:
- Desteklenen cihazlar: **macOS 13 ve sonrası**, **Android 10 ve sonrası** (Bluetooth LE). Windows ve Linux sürümlerinde Bluetooth modu yoktur.
- Bluetooth, Wi-Fi'den çok daha yavaştır (hız cihaza göre değişir, genellikle saniyede birkaç yüz KB'ı geçmez). Metin ve küçük dosyalar için uygundur; büyük dosyalar için Wi-Fi modunu kullanın.
- Cihazlar birkaç metre içinde olmalıdır. Diğer cihazda FastShare açık ve Bluetooth modu seçili olmalıdır.
- Android 10 ve 11'de Bluetooth ile cihaz bulmak için konum izni ve **Konum** açık olmalıdır (Android'in kuralı; FastShare konum bilgisi kullanmaz).
- Bağlantı Wi-Fi modundakiyle aynı şekilde uçtan uca şifrelidir; işletim sisteminin Bluetooth ayarlarından ayrıca eşleştirme yapmanız gerekmez.

## Nasıl çalışır?

```
         6 haneli kod
              │
      Argon2id (yavaş, tuzlu)
        ┌─────┴──────────────┐
   yerel ağ etiketi     DHT bilgi özeti
        │                    │
 UDP yayın/multicast    BitTorrent Mainline DHT
 (aynı ağ, 47821/udp)   (farklı ağlar, sunucusuz buluşma)
        │                    │
   TCP + TLS 1.3        QUIC + UDP delik açma (hole punching)
        └─────────┬──────────┘
          CPace PAKE (kodla karşılıklı doğrulama,
          TLS oturumuna bağlı) → onaylanan tek bağlantı
                  │
      çerçeveli protokol: metin, dosya (256 KB parçalar),
      onay, iptal, ping, yeniden bağlanma
```

- **Buluşma:** Kod, Argon2id ile türetilen iki değere dönüşür. Aynı ağdaki cihazlar yerel ağ etiketiyle UDP yayını yaparak birbirini bulur. Farklı ağlardaki cihazlar türetilen bilgi özetini milyonlarca düğümden oluşan herkese açık BitTorrent DHT ağında ilan eder ve sorgular; böylece hiçbir özel sunucu olmadan birbirlerinin IP:port bilgisine ulaşırlar. DHT'ye yalnızca bu özet ve adres yazılır; kod, dosya ya da metin asla yazılmaz.
- **Bağlantı:** Yerel ağda TCP + TLS 1.3, internette QUIC kullanılır. QUIC, DHT ile aynı UDP soketini paylaşır ve iki taraf aynı anda birbirine paket göndererek NAT'ları delmeye çalışır.
- **Bluetooth:** Cihazlar Bluetooth LE ile kendi GATT hizmetlerini yayınlar ve birbirini bulur; veri, şifresiz bir L2CAP kanalı üzerinde yine TLS 1.3 + CPace ile korunur. İlk eşleşmede (kodla) iki tarafın paylaştığı 256 bitlik bir sır türetilir ve iki cihazda saklanır; sonraki bağlantılar bu sırla PAKE yapar. Yayınlanan bilgiler bu sırdan türetilen kısa etiketlerdir; cihaz adı ya da sır yayınlanmaz.
- **Doğrulama:** TLS sertifikaları her açılışta rastgele üretilir; asıl kimlik doğrulama, eşleşme koduyla yapılan CPace PAKE'dir ve TLS oturumuna bağlanır (araya girme saldırısı yapılamaz). Kodu bilmeyen bağlanamaz ve PAKE sayesinde bağlantı trafiği dinlenerek kod çıkarılamaz. DHT'de görünen özet yavaş Argon2id ile türetildiği için koddan geriye tahmin denemeleri pahalıdır; asıl koruma, kodun yalnızca eşleşme anında kullanılması ve ilk doğrulanan bağlantının kabul edilmesidir.

## Güvenlik notları ve sınırlar

- Kod yalnızca eşleşme süresince geçerlidir; her eşleşme için yeni kod oluşturun. Kodu yalnızca karşı tarafla paylaşın.
- **İnternet üzerinden bağlantı her ağda mümkün olmayabilir.** İki taraf da simetrik NAT / CGNAT arkasındaysa (bazı mobil operatörler, kurumsal ağlar) doğrudan bağlantı kurulamaz; bu, sunucusuz tasarımın doğal sınırıdır. IPv6 olan ağlarda genellikle sorun olmaz. Çözüm: cihazları aynı Wi-Fi'a bağlamak ya da telefonun erişim noktasını kullanmak.
- **Windows:** İmzasız olduğu için SmartScreen uyarı verebilir (*Ek bilgi → Yine de çalıştır*). Güvenlik duvarı sorarsa yerel ağ erişimine izin verin.
- **macOS:** Uygulama Apple tarafından onaylatılmış (notarize) değildir; zip bir Mac'te indirildiyse ilk açılışta *"FastShare" Açılmadı – Apple … doğrulayamadı* uyarısı çıkar (macOS 15 ve sonrasında sağ tık → Aç artık işe yaramaz). Çözüm, bir kez: Terminal'de `xattr -dr com.apple.quarantine ` yazıp (sonda boşlukla) `FastShare.app`'i Terminal penceresine sürükleyin ve Enter'a basın. USB'deki kopyaya yapılırsa diğer Mac'lerde de uyarı çıkmaz. Diğer yol: *Sistem Ayarları → Gizlilik ve Güvenlik → Yine de Aç*; ancak bu yolla macOS uygulamayı geçici bir kopyadan çalıştırabilir ve ayarlar USB'ye kaydedilemez.
- **macOS yerel ağ izni:** İlk bağlantı denemesinde macOS *"yerel ağdaki aygıtları bulma"* izni sorar (pencere tarayıcının arkasında kalabilir); izin verin. İzin verilmezse aynı ağdaki cihazlar birbirini bulamaz ve bağlantı kurulamaz. Sonradan açmak için: *Sistem Ayarları → Gizlilik ve Güvenlik → Yerel Ağ → FastShare*, ardından programı yeniden başlatın. FastShare bu durumu fark ederse arama ekranında da bunu söyler.
- **Aynı ağdaki cihazlar:** Doğrudan yerel ağ üzerinden bağlanır; internet adresi üzerinden bağlanmak çoğu modemde mümkün değildir (NAT hairpinning). Yerel ağ yayınlarını filtreleyen Wi-Fi ağlarında FastShare alt ağdaki adresleri tek tek de dener; misafir ağları gibi cihazları birbirinden yalıtan ağlarda ise bağlantı kurulamaz.
- **Linux:** USB bellekler çoğunlukla çalıştırma izni olmadan bağlanır; `FastShare-Linux.sh` bu durumda programı geçici bir klasöre kopyalayıp oradan başlatır.
- Masaüstü arayüzü yalnızca `127.0.0.1` üzerinde, rastgele erişim anahtarıyla çalışır; ağdaki diğer cihazlar arayüze erişemez.
- **Bluetooth eşleşmeleri:** Eşleşme sırları `FastShare-Data/paired-devices.json` dosyasında (Android'de uygulamanın özel klasöründe) saklanır. USB belleği kaybederseniz diğer cihazdaki eşleşmeyi **Kaldır** ile silin.
- **macOS Bluetooth izni:** Bluetooth modu ilk seçildiğinde macOS Bluetooth izni sorar; izin verin. Sonradan açmak için: *Sistem Ayarları → Gizlilik ve Güvenlik → Bluetooth → FastShare*, ardından programı yeniden başlatın.

## Geliştirme

Gereksinimler: Go (sürüm `go.mod`'da), Android için JDK 17 + Android SDK/NDK. macOS'ta Bluetooth sürücüsü cgo ile (Xcode komut satırı araçları) derlenir; `CGO_ENABLED=0` ile derlenen macOS sürümünde Bluetooth modu olmaz.

```bash
go test ./...                 # çekirdek, DHT ve uçtan uca testler
go run ./desktop              # masaüstü programı (arayüz tarayıcıda açılır)
```

Android kütüphanesi ve APK:

```bash
go install golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
gomobile init
gomobile bind -target=android/arm64,android/arm,android/amd64 -androidapi 24 \
  -o android/app/libs/fastcore.aar ./mobile/fastcore
cd android && ./gradlew assembleRelease
```

Yeni sürüm yayınlamak: `VERSION` dosyasındaki sürümü artırıp (ör. `1.0.1`) varsayılan dala gönderin; ya da `v1.0.1` biçiminde bir etiket gönderin. GitHub Actions ([.github/workflows/build.yml](.github/workflows/build.yml)) testleri Windows, macOS ve Linux'ta çalıştırır; tüm sürümleri derler; o sürüm henüz yayınlanmamışsa etiketi ve Releases sayfasını kendisi oluşturup APK'yı ve USB paketini yükler.

### Proje yapısı

| Klasör | İçerik |
|---|---|
| `core/` | Ortak aktarım motoru: eşleşme, yerel ağ keşfi, PAKE, TLS/QUIC, oturum ve dosya protokolü |
| `dht/` | Sunucusuz buluşma için küçük BitTorrent Mainline DHT istemcisi |
| `desktop/` | Taşınabilir masaüstü programı ve gömülü web arayüzü |
| `desktop/ble/` | macOS CoreBluetooth sürücüsü (Bluetooth modu) |
| `mobile/fastcore/` | Android için gomobile köprüsü |
| `android/` | Android uygulaması (Kotlin, Jetpack Compose) |
| `packaging/` | Simgeler, macOS/Linux paketleme, Windows kaynakları, USB kılavuzu |

### Android imza anahtarı

`android/app/signing/fastshare.jks` **bilerek açık** bırakılmış bir anahtardır: her derleme aynı anahtarla imzalanır ve yeni APK'lar eskilerin üzerine güncelleme olarak kurulur. Anahtar herkese açık olduğundan, kendi dağıtımınız için kendi anahtarınızı kullanmanız önerilir. Depo ayarlarında şu GitHub Actions secrets değerlerini tanımlamanız yeterli:

- `FASTSHARE_KEYSTORE_BASE64`: keystore dosyasının base64 hâli
- `FASTSHARE_KEYSTORE_PASSWORD`, `FASTSHARE_KEY_ALIAS`, `FASTSHARE_KEY_PASSWORD`

(Anahtar değişince telefondaki eski sürümü kaldırıp yenisini kurmak gerekir.)
