package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	filesystem "file-system/internal/fs"
	"file-system/internal/store"
	"file-system/internal/telegram"
)

func main() {
	var (
		token  = flag.String("token", "", "telegram bot token (required)")
		chatID = flag.Int64("chat", 0, "telegram chat/channel id, e.g. -1001234567890 (required)")
		mount  = flag.String("mount", "", "directory to mount the filesystem at (required, must exist)")
		dbPath = flag.String("db", "files-ystem.json", "path to the local metadata index file")
		debug  = flag.Bool("debug", false, "log every FUSE operation (verbose)")
	)
	flag.Parse()

	if *token == "" || *chatID == 0 || *mount == "" {
		flag.Usage()
		log.Fatal("missing required flag(s): -token, -chat and -mount are all required")
	}

	st, err := store.Load(*dbPath)
	if err != nil {
		log.Fatalf("failed to load metadata store %q: %v", *dbPath, err)
	}

	tg, err := telegram.New(*token, *chatID)
	if err != nil {
		log.Fatalf("failed to init telegram client: %v", err)
	}

	root := filesystem.NewRoot(st, tg)

	server, err := fs.Mount(*mount, root, &fs.Options{
		MountOptions: fuse.MountOptions{
			Debug:      *debug,
			FsName:     "file-system",
			Name:       "file-system",
			AllowOther: false,
		},
	})
	if err != nil {
		log.Fatalf("mount at %q failed: %v", *mount, err)
	}

	log.Printf("file-system mounted at %s (chat %d, index %s)", *mount, *chatID, *dbPath)
	log.Printf("unmount with: fusermount -u %s   (or Ctrl+C here)", *mount)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		log.Println("signal received, unmounting...")
		if err := server.Unmount(); err != nil {
			log.Printf("unmount error: %v (try: fusermount -u %s)", err, *mount)
		}
	}()

	server.Wait()
}
