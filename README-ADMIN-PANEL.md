# 👑 LEGEND x HINA — Admin Panel Guide

## Panel kahan khulega?
Bot deploy hone ke baad browser mein apni bot wali website ke aakhir mein `/admin` lagao:

```
https://tumhari-bot-website.com/admin
```

Bot connect page (`/`) ke neeche bhi **👑 Admin Panel** ka link laga diya hai.

## Pehle ye zaroori step karo (warna login nahi hoga)
Admin key ab code mein hardcode **nahi** hai. Hosting par environment variable set karna hoga:

1. Apni hosting kholo (Railway / Render / Heroku / jo bhi use kar rahe ho)
2. **Variables / Environment** section mein jao
3. Ye variable add karo:

```
ADMIN_KEY=tumhari-apni-secret-key
```

4. Bot ko **redeploy / restart** karo
5. Panel mein wahi key likh kar login karo

> ⚠️ Key kisi ke sath share mat karna. Agar `ADMIN_KEY` set nahi hoga to admin APIs band rahen gi — ye security ke liye hai, taake koi bina key ke tumhari VIP keys na dekh sake, na bana sake, na delete kar sake.

## Panel mein kya kya hai?
- **Stats** — total keys, admin keys, auto-allow keys, active bots
- **New VIP Key banao** — key khud likho ya **Generate** button se random key banao
- **Allowed Bots** — bot numbers comma se likho, ya active bot par click karke add karo
- **Auto Allow** — on ho to is key se sab bots chalenge
- **Admin Key** — is key ko admin access milega
- **VIP Keys list** — search, copy, edit aur delete
- **Active Bots** — abhi connected WhatsApp sessions ki list

## Kya change hua hai is version mein?
| File | Change |
|---|---|
| `admin.html` | **Nayi file** — pura admin panel (login + dashboard) |
| `admin.go` | **Nayi file** — admin auth check (`ADMIN_KEY` env se) |
| `main.go` | `/admin` route add hua, admin APIs par auth lock laga |
| `api.go` | Hardcoded admin key hata di, database na ho to crash ki jagah saaf error, key edit mein `is_admin` bhi change ho sakta hai, aur naye whatsmeow version ke hisab se `UpdateBlocklist` build error fix kiya |
| `index.html` | Neeche Admin Panel ka link add hua |
| `Dockerfile` | `admin.html` bhi final image mein copy hoga |

## Security notes
- Pehle admin APIs bina kisi key ke khuli thi — jo bhi URL janta, wo keys dekh/bana/delete kar sakta tha. Ab har admin API par `ADMIN_KEY` check hota hai.
- Panel ki key sirf browser tab mein rehti hai (session storage) — tab band karte hi logout.
- Purani hardcoded key ab kaam nahi karegi. Nayi mazboot key rakho, e.g. lambi random key.

## Masla aaye to?
- **"ADMIN_KEY environment variable set nahi hai"** → hosting par `ADMIN_KEY` set karke redeploy karo.
- **"Database connected nahi hai"** → `DATABASE_URL` environment variable check karo, keys wahi save hoti hain.
- **Panel page nahi khul raha** → confirm karo ke nayi files (`admin.html`, `admin.go`) deploy mein shamil hain aur URL ke aakhir mein `/admin` hai.
