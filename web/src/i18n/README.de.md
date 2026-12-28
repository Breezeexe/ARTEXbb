# Englische Benutzeroberfläche

[English](README.md)

ARTEX BB zeigt die Benutzeroberfläche immer auf Englisch an. Weder die Sprache
des Browsers noch eine früher unter `artex.locale` gespeicherte Auswahl
beeinflussen sie. Das Dokument verwendet `lang="en"` und die Schreibrichtung
von links nach rechts. Verwende `intlLocale` zur Formatierung von Datumsangaben
und Zahlen.

Verwende `t(label, vars)` für englische Oberflächentexte mit optionalen
Platzhaltern wie `{name}`. Dokumente, Chatnachrichten und andere Benutzerinhalte
bleiben in ihrer ursprünglichen Sprache. Beim Einsetzen der Inhalte bleiben
Satzzeichen, Leerraum und Links unverändert.

Führe in `web/` den Befehl `npm run test:i18n` aus, um die englische Oberfläche
und das Ersetzen von Platzhaltern zu prüfen. Der Befehl prüft auch die
Wörterbücher in `locales/`, die vom ursprünglichen Projekt übernommen wurden,
von ARTEX BB aber nicht geladen werden.

## Zu den Wörterbüchern

Die erste Fassung des Wörterbuchs für vereinfachtes Chinesisch übernimmt
Formulierungen aus dem Stand unmittelbar vor Commit `e233c02`, mit dem das
Projekt auf Englisch umgestellt wurde. Für die aktuellen Funktionen kamen
weitere Übersetzungen hinzu. Außerdem wurde die Terminologie der Oberfläche
vereinheitlicht. Die Übersetzung betrifft nur die Oberfläche. Daten aus dem
Backend, Benutzerinhalte, Modellantworten, Protokollkennungen und Ausgaben
von Werkzeugen bleiben unverändert.

Eine Person mit Vietnamesisch als Muttersprache hat das vietnamesische
Wörterbuch anhand der englischen Schlüssel übersetzt und die Fachbegriffe
an den Sprachgebrauch vietnamesischer IT-Sicherheitsfachleute angepasst.
Auch diese Übersetzung beschränkt sich auf die Benutzeroberfläche.
