# Clean-Code-Prinzipien

English version: [clean-code.md](clean-code.md)

ClawDigger stellt jedem Clean-Code-Hinweis das Kürzel des Prinzips voran, um das es geht, und
verlinkt es mit dieser Seite. Mit denselben Kürzeln wählst du in der `.clawdigger.yml` aus, welche
Prinzipien ein Repository prüfen lässt:

```yaml
clean_code:
  principles: [DRY, KISS]
```

Ohne diese Angabe gelten alle. Hinweise zu Clean Code blockieren nie. Die Prinzipien stammen von
der Initiative [Clean Code Developer](https://ccd_school.gitbooks.io/clean-code-developer-com/content/02grades/06_Red_Grade.html), die Erklärungen sind eigene.
Manche Kürzel, etwa BOO, SCC und COMP, sind anderswo weniger üblich. Der genaue Wortlaut, nach dem das
Modell prüft, steht unter der ID der Regel in [`clean-code.md`](../internal/review/rules/clean-code.md) (englisch).

| Kürzel | Prinzip | Regel |
| --- | --- | --- |
| [DRY](#dry) | Don't repeat yourself (Wiederhole dich nicht) | CC-RED-01 |
| [KISS](#kiss) | Keep it simple, stupid (Halte es einfach) | CC-RED-02 |
| [BOO](#boo) | Beware of optimisations (Vorsicht vor Optimierungen) | CC-RED-03 |
| [FCOI](#fcoi) | Favour composition over inheritance (Komposition statt Vererbung) | CC-RED-04 |
| [IOSP](#iosp) | Integration operation segregation principle (Integration und Operation trennen) | CC-RED-05 |
| [RCA](#rca) | Root cause analysis (Ursachenanalyse) | CC-RED-06 |
| [SLA](#sla) | Single level of abstraction (Eine Abstraktionsebene) | CC-ORA-01 |
| [SRP](#srp) | Single responsibility principle (Eine Verantwortung) | CC-ORA-02 |
| [SOC](#soc) | Separation of concerns (Trennung der Belange) | CC-ORA-03 |
| [SCC](#scc) | Source code conventions (Konventionen und Namen) | CC-ORA-04 |
| [ISP](#isp) | Interface segregation principle (Kleine Schnittstellen) | CC-YEL-01 |
| [DIP](#dip) | Dependency inversion principle (Abhängigkeiten umkehren) | CC-YEL-02 |
| [LSP](#lsp) | Liskov substitution principle (Ersetzbare Subtypen) | CC-YEL-03 |
| [POLA](#pola) | Principle of least astonishment (Keine Überraschungen) | CC-YEL-04 |
| [IHP](#ihp) | Information hiding principle (Inneres verbergen) | CC-YEL-05 |
| [OCP](#ocp) | Open closed principle (Offen für Erweiterung) | CC-GRN-01 |
| [TDA](#tda) | Tell, don't ask (Sagen statt fragen) | CC-GRN-02 |
| [LOD](#lod) | Law of Demeter (Gesetz von Demeter) | CC-GRN-03 |
| [IRD](#ird) | Implementation reflects design (Code spiegelt den Entwurf) | CC-BLU-01 |
| [YAGNI](#yagni) | You aren't gonna need it (Du wirst es nicht brauchen) | CC-BLU-02 |
| [COMP](#comp) | Component orientation (Getrennte Komponenten) | CC-BLU-03 |

## DRY

**Don't repeat yourself (Wiederhole dich nicht)**

Jedes Wissen hat genau eine Stelle im Code. Steht es an mehreren, muss eine spätere Änderung alle erreichen, und die vergessene wird zum Fehler. Code, der nur ähnlich aussieht, sich aber aus verschiedenen Gründen ändert, ist keine Wiederholung.

Beispiel: Der Beginn des Abrechnungsmonats wird in drei Funktionen berechnet.

## KISS

**Keep it simple, stupid (Halte es einfach)**

Von zwei Lösungen mit gleichem Verhalten ist die besser, die man beim Lesen schneller versteht.

Beispiel: Eine Klasse mit Registrierung entscheidet zwischen zwei festen Fällen, wo ein `if` genügt.

## BOO

**Beware of optimisations (Vorsicht vor Optimierungen)**

Schnellerer Code ist oft schwerer zu lesen. Ohne Messung oder genannten Grund geht Lesbarkeit vor.

Beispiel: Eine Schleife ist von Hand ausgerollt, und niemand hat gemessen, ob es etwas bringt.

## FCOI

**Favour composition over inheritance (Komposition statt Vererbung)**

Eine Klasse, die nur Code wiederverwenden will, sollte ein Objekt der anderen Klasse halten, statt von ihr zu erben. Vererbung bindet sie an alle Einzelheiten der Basisklasse.

Beispiel: `Report` erbt von `Database`, um `query()` aufrufen zu können.

## IOSP

**Integration operation segregation principle (Integration und Operation trennen)**

Eine Funktion ruft entweder andere Funktionen des Projekts auf (Integration) oder enthält selbst Logik (Operation). Mischt sie beides, lassen sich weder Ablauf noch Logik allein testen.

Beispiel: Eine Funktion lädt eine Bestellung, berechnet den Rabatt in verschachtelten Bedingungen und ruft dann die Funktion auf, die die Rechnung verschickt.

## RCA

**Root cause analysis (Ursachenanalyse)**

Ein Problem wird dort gelöst, wo es entsteht. Wer nur das Symptom überdeckt, lässt die Ursache bestehen, und sie zeigt sich an anderer Stelle wieder.

Beispiel: Eine Pause von zwei Sekunden verdeckt, dass niemand auf das Ende eines Schreibvorgangs wartet.

## SLA

**Single level of abstraction (Eine Abstraktionsebene)**

Alle Zeilen einer Funktion liegen auf derselben Ebene: entweder grober Ablauf oder feine Einzelheit. Bei Sprüngen dazwischen verliert man beim Lesen den Faden.

Beispiel: Zwischen `load()` und `save()` verschiebt eine Funktion einzelne Bits.

## SRP

**Single responsibility principle (Eine Verantwortung)**

Eine Einheit hat genau einen Grund, sich zu ändern. Bei zwei unabhängigen Gründen gefährdet eine Änderung für den einen den anderen.

Beispiel: Eine Klasse kennt sowohl die Steuerregeln als auch das Layout der Rechnung.

## SOC

**Separation of concerns (Trennung der Belange)**

Belange, die nichts miteinander zu tun haben, etwa Berechnung, Speicherung, Anzeige und Protokoll, bleiben getrennt. So lässt sich jeder allein verstehen, testen und ersetzen.

Beispiel: Die Formel für den Preis steht mitten in einer SQL-Abfrage und dem HTML darum herum.

## SCC

**Source code conventions (Konventionen und Namen)**

Namen sagen, was der Code tut, und Kommentare erklären das Warum, nicht das Was. Ein falscher Name führt alle in die Irre, die nur den Aufruf lesen. Persönlicher Geschmack ist kein Grund für einen Hinweis.

Beispiel: `is_valid()` liefert auch für Einträge wahr, die nie geprüft wurden.

## ISP

**Interface segregation principle (Kleine Schnittstellen)**

Niemand muss sich mit Methoden oder Parametern befassen, die er nicht braucht. Mehrere kleine Schnittstellen sind besser als eine große.

Beispiel: Ein Sensor, der nur messen kann, muss `write()` implementieren und wirft dort einen Fehler.

## DIP

**Dependency inversion principle (Abhängigkeiten umkehren)**

Kernlogik hängt von einer Abstraktion ab, nicht direkt von Datenbank, Netzwerk oder Gerät. Dann lässt sie sich ohne diese testen.

Beispiel: Die Funktion, die eine Rechnung berechnet, öffnet selbst die Verbindung zur Datenbank.

## LSP

**Liskov substitution principle (Ersetzbare Subtypen)**

Ein Subtyp kann überall stehen, wo sein Basistyp erwartet wird. Er nimmt dieselben Eingaben an und hält dieselben Zusagen ein.

Beispiel: Eine spezielle Liste verweigert `append()`, obwohl jeder Aufrufer des Basistyps es benutzen darf.

## POLA

**Principle of least astonishment (Keine Überraschungen)**

Eine Funktion tut das, was Name und Signatur erwarten lassen, und sonst nichts.

Beispiel: `get_user()` legt den Benutzer an, wenn es ihn nicht gibt.

## IHP

**Information hiding principle (Inneres verbergen)**

Eine öffentliche Schnittstelle zeigt nur, was Aufrufer brauchen. Was sichtbar ist, wird benutzt und lässt sich dann kaum noch ändern.

Beispiel: Eine Methode gibt das interne Dictionary heraus, und Aufrufer beginnen, es zu ändern.

## OCP

**Open closed principle (Offen für Erweiterung)**

Eine neue Variante lässt sich ergänzen, ohne bestehenden Code an mehreren Stellen zu ändern. Das zählt nur, wenn weitere Varianten schon absehbar sind.

Beispiel: Jedes neue Dateiformat braucht einen weiteren Zweig in vier Funktionen.

## TDA

**Tell, don't ask (Sagen statt fragen)**

Sag einem Objekt, was es tun soll, statt seinen Zustand zu holen, außen zu entscheiden und ihn zurückzuschreiben. Die Regel steht dann an einer Stelle, direkt bei den Daten.

Beispiel: Ein Aufrufer liest den Kontostand, vergleicht ihn und setzt einen neuen, statt `withdraw()` aufzurufen.

## LOD

**Law of Demeter (Gesetz von Demeter)**

Code spricht nur mit seinen direkten Nachbarn. Greift er durch mehrere Objekte hindurch, hängt er vom Aufbau entfernter Teile ab. Verkettete Aufrufe an einem Builder oder einer Datenstruktur sind in Ordnung.

Beispiel: `order.customer.address.country.tax_rate`

## IRD

**Implementation reflects design (Code spiegelt den Entwurf)**

Der Code folgt der dokumentierten Architektur und ihren Schichten. Wer sie umgeht, macht die Dokumentation falsch und die nächste Änderung unberechenbar.

Beispiel: Eine Seite der Weboberfläche schreibt in die Datenbank, obwohl alle anderen über die Dienstschicht gehen.

## YAGNI

**You aren't gonna need it (Du wirst es nicht brauchen)**

Gebaut wird nur, was jetzt gebraucht wird. Optionen und Schichten auf Vorrat kosten Lesen, Testen und Pflege und passen oft nicht, wenn der Bedarf kommt.

Beispiel: Ein Parameter `retries`, den kein Aufrufer je setzt.

## COMP

**Component orientation (Getrennte Komponenten)**

Das Programm besteht aus Teilen mit klaren Verträgen, die möglichst wenig voneinander wissen und nie im Kreis voneinander abhängen.

Beispiel: Das Modul für Einstellungen importiert die Webseite, die selbst die Einstellungen braucht.
