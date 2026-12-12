## FastShare __VERSION__

Telefon ↔ bilgisayar ve bilgisayar ↔ bilgisayar arasında, kod ile eşleşip **aracı sunucu olmadan** doğrudan ve uçtan uca şifreli metin / dosya aktarımı.

### Hangi dosyayı indirmeliyim?

| Dosya | Ne için |
|---|---|
| **FastShare-USB.zip** | Taşınabilir paket: Windows, macOS ve Linux sürümleri bir arada. Zip'i USB belleğe açın; hangi bilgisayara takarsanız oradaki dosyayı çalıştırın. |
| **FastShare.apk** | Android uygulaması (Android 7.0 ve üzeri; Bluetooth modu için 10 ve üzeri). |
| FastShare-Windows.exe | Yalnızca Windows (64 bit) programı. |
| FastShare-Windows-ARM64.exe | Windows on ARM için. |
| FastShare-macOS.zip | Yalnızca macOS uygulaması (Apple Silicon + Intel). |
| FastShare-Linux-x64 / FastShare-Linux-ARM64 | Yalnızca Linux programı (`chmod +x` ile çalıştırın). |
| SHA256SUMS.txt | Dosyaların SHA-256 özetleri. |

### Kısaca kullanım
1. Bir cihazda **Kod oluştur**'a basın.
2. Diğer cihazda bu 6 haneli kodu girip **Bağlan**'a basın.
3. Bağlanınca metin kutusundan metin, **Dosya gönder** ile dosya gönderin.

### 1.1.1 düzeltmesi
- macOS: FastShare arka planda çalışırken uygulamayı yeniden açmak "yanıt vermiyor" hatası veriyordu. Artık arayüz açılır. FastShare çalışırken menü çubuğunda simgesi görünür; buradan arayüzü açabilir ya da programı kapatabilirsiniz.

### 1.1.0'da yeni: Bluetooth modu
- Ana ekrandaki **Wi-Fi / İnternet | Bluetooth** seçicisiyle internet ve Wi-Fi olmadan, yakındaki cihazla Bluetooth üzerinden aktarım. Seçim hatırlanır.
- Cihazlar **bir kez** kodla eşleştirilir; sonra kod gerekmez, açılışta kendiliğinden bağlanır. Eşleşmeler listeden kaldırılabilir.
- macOS 13+ ve Android 10+ cihazlarda çalışır. Bluetooth, Wi-Fi'den çok daha yavaştır; büyük dosyalar için Wi-Fi modunu kullanın.
- macOS sürümü artık macOS 13 (Ventura) veya üstünü gerektirir.

> **macOS:** Zip bir Mac'te indirildiyse ilk açılışta "Apple … doğrulayamadı" uyarısı çıkar. Bir kez Terminal'de `xattr -dr com.apple.quarantine ` yazıp (sonda boşlukla) `FastShare.app`'i Terminal'e sürükleyin ve Enter'a basın. Ayrıntılar `BENIOKU.txt` içinde.

Ayrıntılar ve sorun giderme için depodaki [README](__REPO_URL__#readme) dosyasına bakın.
