# phono (SDK Go)

Écrire, laisser un vocal, appeler, écouter ses événements, et parler dans un
appel — au nom d'un identifiant Phono (`@bot.acme`), avec sa clé API.

```bash
go get github.com/raucheacho/phono-go
```

## Messages et appels

```go
client := phono.New("https://phonoapi.raucheacho.com", os.Getenv("PHONO_API_KEY"))

client.SendText(ctx, "jean.acme", "Votre colis arrive à 15 h.")

call, _ := client.Call(ctx, "jean.acme")            // ça sonne chez Jean
client.Connect(ctx, "jean.acme", "client.globex")   // mise en relation, sans nous

c, _ := client.Contacts(ctx) // qui l'agent peut joindre : c.Team, c.Contacts ; et c.Recent
```

## Événements

```go
client.Listen(ctx, func(ev phono.Event) {
    switch ev.Type {
    case phono.EventMessageCreated:
        m, _ := ev.Message()
        fmt.Println(m.Sender.Handle, m.Message.Text()) // un vocal donne sa transcription
    case phono.EventCallRinging:
        c, _ := ev.Call()
        go answer(c) // rendre la main vite
    }
})
```

## Brancher un agent vocal (paquet `voice`, cgo + libopus)

Phono transporte la voix ; l'agent garde ses oreilles (STT), son cerveau et
sa voix (TTS). `Serve` décroche, `Dial` appelle ; les deux donnent un
`voice.Call`, en PCM à la fréquence de l'agent.

```go
voice.Serve(ctx, client, voice.Options{
    Rate:     16000,                                       // ce qu'attend le STT, ce que sort le TTS
    MaxCalls: 4,                                           // au-delà : occupé
    Accept:   func(ctx context.Context, c *phono.Call) bool { return true },
}, func(ctx context.Context, call *voice.Call) {           // une goroutine par appel
    // call.Peer : qui appelle (phono.Handle)
    call.OnSpeech(func(pcm []int16) {                      // 20 ms, à 16 kHz
        stt.Feed(pcm)
        if voice.Level(pcm) > -35 && call.Speaking() {
            call.Interrupt()                               // barge-in
        }
    })
    for reply := range agent.Replies(ctx) {                // ctx est annulé quand l'appelant raccroche
        call.Write(tts.Speak(reply))                       // non bloquant, part au rythme réel
    }
})                                                         // le handler rend la main : on raccroche

call, err := voice.Dial(ctx, client, "jean.acme", voice.Options{Rate: 16000})
// err == voice.ErrNotAnswered : refusé, pas de réponse ; sinon call.Hangup() à la fin
```

Phono a déjà filtré qui peut appeler l'agent (son organisation, ses
contacts) ; `Accept` restreint encore.

## Parler et écouter, sans Serve

```go
call, _ = client.Answer(ctx, call.ID)
audio, _ := client.JoinAudio(ctx, call)
s, _ := voice.Open(audio)

s.OnSpeech(func(sender string, pcm []int16) {   // 20 ms, 48 kHz mono
    stt.Feed(voice.Resample(pcm, voice.SampleRate, 16000))
    if voice.Level(pcm) > -35 && s.Speaking() {
        s.Interrupt() // barge-in : l'humain reprend la parole
    }
})

s.Write(voice.Resample(ttsChunk, 24000, voice.SampleRate)) // non bloquant, part au rythme réel
```

`Write` met en file et envoie une trame toutes les 20 ms, comme un TTS qui
streame. `Interrupt` vide la file : l'agent se tait à la trame suivante, et
l'app d'en face jette ce qu'elle gardait de la phrase coupée.

Le paquet racine est sans cgo : l'audio y circule en paquets Opus
(`Audio.SendOpus`, `Audio.OnFrame`). `voice` demande libopus
(`brew install opus`, `apt install libopus-dev`).

## Format sur le fil

Celui de goul-audio, à l'octet près (`wire`) : `stream_id u32 | seq u16 | Opus`,
20 ms, 48 kHz mono, sur un sujet Konet en mode multiplex.

## Tests

```bash
go test ./...                                         # sans serveur
PHONO_E2E_URL=http://localhost:8080 go test ./voice   # bout en bout : vrai backend, vrai Konet
```
