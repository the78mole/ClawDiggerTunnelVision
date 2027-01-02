# Web page with sign-in behind Nginx Proxy Manager, step by step

Deutsche Fassung: [web-page-nginx-proxy-manager_de.md](web-page-nginx-proxy-manager_de.md)

This page puts the web page of ClawDigger behind Nginx Proxy Manager with HTTPS and a sign-in
through GitHub, and keeps it in your own network. What the sign-in does and what every setting
means is in [Installation, Sign-in on the web page](installation.md#sign-in-on-the-web-page). The
order has worked in a real installation with Nginx Proxy Manager 2.12.3.

The examples use these values, replace them with yours:

| Example | Meaning |
| --- | --- |
| `clawdigger.example.com` | the name in your browser |
| `192.168.1.20` | address of the computer with ClawDigger that the proxy reaches |
| `203.0.113.7` | your public address |

The web page has to be on, and the proxy has to reach it. Both are set in `.env`, see
[Installation, Web page](installation.md#web-page): `COMPOSE_PROFILES` contains `web`, and
`CLAWDIGGER_WEB_ADDRESS=192.168.1.20`.

The sign-in comes before the proxy host: so the page is never reachable under its new name
without one.

## 1. Name and certificate

`clawdigger.example.com` should point to the address of the proxy in your network. Let's Encrypt
cannot reach such a name from outside, so its certificate needs the *DNS Challenge* in *SSL
Certificates* of Nginx Proxy Manager. A wildcard certificate such as `*.example.com` also fits, but
only for names with exactly one part in front.

## 2. GitHub App

Open your app under [GitHub Apps](https://github.com/settings/apps), *Edit*.

1. *General*, *Identifying and authorizing users*, *Redirect URI*:
   `https://clawdigger.example.com/sign-in/github/callback`. The tick at *Allow wildcard matching*
   stays off, and so does *Request user authorization (OAuth) during installation*. *Save changes*.
2. Note the *Client ID* at the top of the same page.
3. *Credentials*, *Client secrets*, *New secret*. GitHub shows it only once, so leave the page
   open until the next step is done.

## 3. Secret and password

In the folder with `compose.yml`:

```sh
sudo install -d -m 500 -o 10001 web-secrets
read -rsp 'Client secret: ' s && printf %s "$s" |
  sudo install -m 400 -o 10001 /dev/stdin web-secrets/github-client-secret; unset s
```

`read -s` is for bash. It does not show what you paste, and the secret does not end up in the
history of the shell.

For the days on which GitHub is not available, also create a password. The command prints a line
that begins with `v1:`:

```sh
docker compose run --rm --no-deps web password
```

This line is not the password, but whoever has it can try passwords against it. It only belongs into
`clawdigger.yml`.

## 4. Switch the sign-in on

Enter `web.address: https://clawdigger.example.com` and `web.sign_in` in `clawdigger.yml`, as shown in
[Installation](installation.md#sign-in-on-the-web-page). If the hash is in it, nobody else should
read the file. The containers run as user 10001 and have to:

```sh
sudo chgrp 10001 clawdigger.yml && sudo chmod 640 clawdigger.yml
docker compose up -d --force-recreate service web
```

Both containers need the change: `web` shows the form, and `service` decides who may sign in.

**Check:** the page leads to the sign-in, whatever you open.

```sh
curl -s -o /dev/null -w '%{http_code} %{redirect_url}\n' \
  -H 'Host: clawdigger.example.com' http://192.168.1.20:8080/    # 303 .../sign-in
```

If the computer has an address that only the proxy reaches, now change `CLAWDIGGER_WEB_ADDRESS` to it in `.env` and run `docker compose up -d`. The page then no longer answers
without encryption in the rest of your network.

## 5. Access list and proxy host

In Nginx Proxy Manager, *Access Lists*, *Add Access List*. *Authorization* stays empty. Under
*Access*, allow the addresses of your own network, for example `192.168.0.0/16`. The rest is
refused by itself. Then *Hosts*, *Proxy Hosts*, *Add Proxy Host*:

1. *Details*: domain name `clawdigger.example.com`, scheme `http`, `192.168.1.20`, port `8080`,
   and **the access list**. *Cache Assets* stays off, because it would pass files without the list.
2. *Custom locations*: empty.
3. *SSL*: the certificate of step 1, *Force SSL*.
4. *Advanced*: only this line.

   ```nginx
   set_real_ip_from unix:;
   ```

   Nginx Proxy Manager believes the header `X-Real-IP` if a request comes from a private address,
   from Cloudflare or from CloudFront. Then a sender could pretend to be in your network. This line
   makes it believe nobody. Do not run such a service in front of this name. The page is only for
   your network, and the list would see the service instead of the visitor.
   Do not add a `location` here, the access list would not apply to it.

**Check:** from your network, and through your public address, if the proxy also serves the
internet.

```sh
url=clawdigger.example.com
curl -s -o /dev/null -w '%{http_code}\n' "http://$url/"     # 301, Force SSL works
curl -s -o /dev/null -w '%{http_code}\n' "https://$url/"    # 303, on to the sign-in
curl -s -o /dev/null -w '%{http_code}\n' --resolve "$url:443:203.0.113.7" "https://$url/"    # 403
```

The last line only means something if the log of the proxy host shows your public address as
*Client* for it. Otherwise test with a phone outside your Wi-Fi. If visitors from the internet
appear with a private address, the list lets them in: repair that first.

## 6. Sign in

Open `https://clawdigger.example.com`, sign in with GitHub, sign out, and sign in once more with the
name and the password. So you know that the password works before you need it.

## If something does not work

| What you see | Reason |
| --- | --- |
| GitHub says that the `redirect_uri` is wrong | The *Redirect URI* in the app and `web.address` do not match exactly |
| *GitHub has not confirmed the sign-in* | `docker compose logs web` names the reason, for example a wrong client secret |
| *The GitHub account ... may not sign in here* | The account is not in `accounts`, or another one has used this name here before. The page shows its number, which you can enter instead. Then restart `service` and `web` as in step 4 |
| *The coordinator of the service does not answer* | The container `service` does not run or has just started: `docker compose logs service` |
| *This sign-in has expired* | More than ten minutes went by, the sign-in was started twice, or the browser refuses cookies |
| 403 from the proxy | Your address is not in the access list. The log of the proxy host shows which one it sees |
| *Unknown name* | The proxy does not pass on the header `Host`, or `web.address` has another name |
| 502 | The proxy does not reach the page, look at `CLAWDIGGER_WEB_ADDRESS` |
| The container `web` does not start | `docker compose logs web`, often an empty secret or a damaged hash |

After every restart of the web page, also after an update, everybody has to sign in again.
