// Command sentinel-mobile-agent is a passive external MediaMTX integration.
// It neither imports nor starts the VMS management entrypoint.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sentinel-linux/internal/link/remote"
	"sentinel-linux/internal/recorder"
	"sentinel-linux/internal/videogw"
)

var Version="dev"

func main(){
	if err:=run();err!=nil {slog.Error("mobile agent stopped","err",err);os.Exit(1)}
}

func run() error {
	data:=flag.String("data","","private agent state directory (existing, 0700)")
	source:=flag.String("source","","existing external MediaMTX recording directory")
	zone:=flag.String("source-tz","","explicit timezone for legacy zone-less names; optional")
	management:=flag.String("management","","enrolled management HTTPS control URL")
	enrollFile:=flag.String("enroll-file","","file containing a one-time enrollment token")
	listen:=flag.String("listen","127.0.0.1:39092","agent video listener")
	video:=flag.String("video-url","","site-configured agent video origin")
	cert:=flag.String("tls-cert","","trusted TLS certificate for non-loopback video")
	key:=flag.String("tls-key","","TLS private key")
	live:=flag.String("live-hls","","optional existing loopback MediaMTX HLS stream URL, e.g. http://127.0.0.1:8888/dashcam")
	whep:=flag.String("live-whep","","optional existing loopback MediaMTX WebRTC stream URL, e.g. http://127.0.0.1:8889/dashcam")
	icePort:=flag.Int("live-ice-port",8189,"existing MediaMTX WebRTC ICE port (advertised, not opened by agent)")
	version:=flag.Bool("version",false,"print version")
	flag.Parse()
	if *version {fmt.Println(Version);return nil}
	d,s,err:=recorder.ValidatePassivePaths(*data,*source)
	if err!=nil {return err}
	ctx,stop:=signal.NotifyContext(context.Background(),os.Interrupt,syscall.SIGTERM)
	defer stop()
	host,_,err:=net.SplitHostPort(*listen)
	if err!=nil || net.ParseIP(host)==nil || net.ParseIP(host).IsUnspecified() {
		return errors.New("listen must be a specific local IP address and port")
	}
	v,err:=url.Parse(*video)
	if err!=nil || v.Hostname()=="" || v.User!=nil || v.Path!="" || v.RawQuery!="" || v.Fragment!="" {
		return errors.New("explicit video origin required")
	}
	loop:=net.ParseIP(host).IsLoopback()
	var tlsConfig *tls.Config
	if v.Scheme=="https" {
		pair,err:=tls.LoadX509KeyPair(*cert,*key)
		if err!=nil {return err}
		tlsConfig=&tls.Config{Certificates:[]tls.Certificate{pair},MinVersion:tls.VersionTLS12}
	} else if v.Scheme!="http" || !loop || !net.ParseIP(v.Hostname()).IsLoopback() || v.Port()=="" {
		return errors.New("remote video requires trusted HTTPS")
	}
	id,err:=remote.LoadIdentity(d)
	if errors.Is(err,remote.ErrNotEnrolled) && *enrollFile!="" {
		st,e:=os.Stat(*enrollFile)
		if e!=nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077!=0 {return errors.New("enrollment token file must be private")}
		b,e:=os.ReadFile(*enrollFile)
		if e!=nil {return e}
		id,err=remote.Enroll(ctx,d,remote.EnrollOptions{Management:*management,Token:strings.TrimSpace(string(b)),Version:Version})
	}
	if err!=nil {return err}
	if *management!="" && strings.TrimRight(*management,"/")!=id.Management {
		return errors.New("management address differs from enrolled identity")
	}
	if tlsConfig==nil {
		u,e:=url.Parse(id.Management)
		if e!=nil || !net.ParseIP(u.Hostname()).IsLoopback() {return errors.New("HTTP video is only for loopback fixtures")}
	}
	a,err:=recorder.OpenPassiveAgent(d,s,*zone,id.ServerID,Version)
	if err!=nil {return err}
	defer a.Close()
	if err:=a.ConfigureLiveHLS(*live);err!=nil {return err}
	if err:=a.ConfigureLiveWHEP(*whep,*icePort);err!=nil {return err}
	client:=&remote.Client{ID:id,Recorder:a,Version:Version,VideoURL:*video}
	mux:=http.NewServeMux()
	mux.Handle(videogw.Prefix,remote.VideoPlane(a.Video(),a.VideoTokens))
	ln,err:=net.Listen("tcp",*listen)
	if err!=nil {return err}
	defer ln.Close()
	srv:=&http.Server{Handler:mux,TLSConfig:tlsConfig,ReadHeaderTimeout:10*time.Second,IdleTimeout:60*time.Second,
		BaseContext:func(net.Listener)context.Context{return ctx}}
	done:=make(chan struct{})
	go func(){defer close(done);a.Run(ctx)}()
	clientDone:=make(chan struct{})
	go func(){defer close(clientDone);client.Run(ctx)}()
	errc:=make(chan error,1)
	go func(){
		if tlsConfig!=nil {errc<-srv.ServeTLS(ln,"","")} else {errc<-srv.Serve(ln)}
	}()
	slog.Info("passive mobile agent listening","addr",*listen,"server",id.ServerID)
	select {
	case <-ctx.Done():err=nil
	case err=<-errc:
	}
	stop()
	shutdown,cancel:=context.WithTimeout(context.Background(),10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	<-done
	<-clientDone
	if errors.Is(err,http.ErrServerClosed){return nil}
	return err
}
